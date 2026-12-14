package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/cloud-barista/cm-cicada/pkg/api/rest/model"
)

// ConfigFile describes one task component example JSON entry under
// lib/airflow/example/task_component/.
//
// Two formats are supported in the same directory:
//   - V1 (legacy, kept under legacy/): Swagger introspection — set
//     api_connection_id / swagger_yaml_endpoint / endpoint / method,
//     or extra for native Airflow operators.
//   - V2 (catalog-based): set type + spec directly. Skips Swagger fetch.
//
// Files are distinguished at runtime: when `type` is non-empty the descriptor
// is treated as V2.
type ConfigFile struct {
	Name        string `json:"name"`
	Description string `json:"description"`

	// V1 fields (Swagger fetch path).
	APIConnectionID     string                 `json:"api_connection_id,omitempty"`
	SwaggerYAMLEndpoint string                 `json:"swagger_yaml_endpoint,omitempty"`
	Endpoint            string                 `json:"endpoint,omitempty"`
	Method              string                 `json:"method,omitempty"`
	Extra               map[string]interface{} `json:"extra,omitempty"`

	// V2 fields (catalog-based, no Swagger fetch).
	Type string         `json:"type,omitempty"`
	Spec map[string]any `json:"spec,omitempty"`
}

// SwaggerSpec is a minimal API document model tailored for TaskComponent
// introspection - only fields we actually consume are declared. Swagger 2.0
// documents decode into it directly. OpenAPI 3.x documents are decoded into
// the same struct and then reshaped into the 2.0 layout by normalizeOpenAPI3,
// so the rest of the package only reads BasePath and Definitions.
type SwaggerSpec struct {
	Swagger     string                 `yaml:"swagger"`
	OpenAPI     string                 `yaml:"openapi,omitempty"`
	BasePath    string                 `yaml:"basePath"`
	Servers     []Server               `yaml:"servers,omitempty"`
	Paths       map[string]PathItem    `yaml:"paths"`
	Definitions map[string]SchemaModel `yaml:"definitions"`
	Components  Components             `yaml:"components,omitempty"`
}

// Server is an OpenAPI 3 server object.
type Server struct {
	URL       string                    `yaml:"url"`
	Variables map[string]ServerVariable `yaml:"variables,omitempty"`
}

// ServerVariable is an OpenAPI 3 server variable. Only the default value is
// used to expand the server URL.
type ServerVariable struct {
	Default string `yaml:"default"`
}

// Components is the OpenAPI 3 components object. Only schemas are consumed.
type Components struct {
	Schemas map[string]SchemaModel `yaml:"schemas,omitempty"`
}

type SchemaModel struct {
	Type        string                 `yaml:"type"`
	Required    []string               `yaml:"required"`
	Properties  map[string]SchemaModel `yaml:"properties"`
	Items       *SchemaModel           `yaml:"items,omitempty"`
	Ref         string                 `yaml:"$ref,omitempty"`
	AllOf       []SchemaModel          `yaml:"allOf,omitempty"`
	Description string                 `yaml:"description,omitempty"`
	Default     interface{}            `yaml:"default,omitempty"`
	Enum        []string               `yaml:"enum,omitempty"`
	Example     interface{}            `yaml:"example,omitempty"`
}

// PathItem maps a lower-case HTTP method to its operation.
type PathItem map[string]Operation

// httpMethods lists the path item keys that hold an operation.
var httpMethods = map[string]bool{
	"get": true, "put": true, "post": true, "delete": true,
	"options": true, "head": true, "patch": true, "trace": true,
}

// UnmarshalYAML decodes only the HTTP method keys of a path item as
// operations. Path-level parameters are merged into every operation unless
// the operation declares a parameter with the same name and location. Other
// path-level keys (summary, description, servers, $ref, extensions) are
// ignored instead of failing the whole document.
func (p *PathItem) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: path item is not a mapping", node.Line)
	}
	item := PathItem{}
	var shared []Parameter
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		value := node.Content[i+1]
		switch {
		case httpMethods[strings.ToLower(key)]:
			var op Operation
			if err := value.Decode(&op); err != nil {
				return err
			}
			item[strings.ToLower(key)] = op
		case key == "parameters":
			if err := value.Decode(&shared); err != nil {
				return err
			}
		}
	}
	if len(shared) > 0 {
		for method, op := range item {
			op.Parameters = mergeParameters(op.Parameters, shared)
			item[method] = op
		}
	}
	*p = item
	return nil
}

// mergeParameters returns the operation parameters followed by the path-level
// parameters the operation does not override (same name and location).
func mergeParameters(own, shared []Parameter) []Parameter {
	out := make([]Parameter, 0, len(own)+len(shared))
	out = append(out, own...)
	for _, sp := range shared {
		overridden := false
		for _, op := range own {
			if op.Name == sp.Name && op.In == sp.In {
				overridden = true
				break
			}
		}
		if !overridden {
			out = append(out, sp)
		}
	}
	return out
}

type Operation struct {
	OperationID string      `yaml:"operationId"`
	Description string      `yaml:"description"`
	Parameters  []Parameter `yaml:"parameters"`
	// RequestBody is the OpenAPI 3 request body. Swagger 2.0 carries the body
	// as an "in: body" parameter instead.
	RequestBody *RequestBody `yaml:"requestBody,omitempty"`
	// Responses maps status code (e.g. "200") -> response definition. Used to
	// derive the response_schema of the generated task component.
	Responses map[string]Response `yaml:"responses,omitempty"`
}

// RequestBody is an OpenAPI 3 request body object.
type RequestBody struct {
	Required bool                 `yaml:"required,omitempty"`
	Content  map[string]MediaType `yaml:"content,omitempty"`
}

// MediaType is an OpenAPI 3 media type object. Only the schema is consumed.
type MediaType struct {
	Schema *SchemaModel `yaml:"schema,omitempty"`
}

// Response is a response object. Swagger 2.0 puts the body schema in Schema,
// OpenAPI 3 puts it under Content keyed by media type.
type Response struct {
	Description string               `yaml:"description,omitempty"`
	Schema      *SchemaModel         `yaml:"schema,omitempty"`
	Content     map[string]MediaType `yaml:"content,omitempty"`
}

type Parameter struct {
	Name        string       `yaml:"name"`
	In          string       `yaml:"in"`
	Required    bool         `yaml:"required"`
	Type        string       `yaml:"type"`
	Schema      *SchemaModel `yaml:"schema,omitempty"`
	Description string       `yaml:"description,omitempty"`
	Default     interface{}  `yaml:"default,omitempty"`
	Enum        []string     `yaml:"enum,omitempty"`
	Example     interface{}  `yaml:"example,omitempty"`
}

// mediaTypeSchema picks the schema of an OpenAPI 3 content map:
// application/json when present, otherwise the first media type in key order.
func mediaTypeSchema(content map[string]MediaType) *SchemaModel {
	if len(content) == 0 {
		return nil
	}
	if mt, ok := content["application/json"]; ok {
		return mt.Schema
	}
	keys := make([]string, 0, len(content))
	for k := range content {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return content[keys[0]].Schema
}

// serverVariablePattern matches a {name} placeholder in a server URL.
var serverVariablePattern = regexp.MustCompile(`\{([^{}]+)\}`)

// serverBasePath returns the path part of an OpenAPI 3 server URL, with
// {variables} replaced by their defaults. Absolute URLs keep only the path.
func serverBasePath(server Server) (string, error) {
	raw := serverVariablePattern.ReplaceAllStringFunc(server.URL, func(m string) string {
		if v, ok := server.Variables[m[1:len(m)-1]]; ok {
			return v.Default
		}
		return m
	})
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid server url %q: %v", server.URL, err)
	}
	path := strings.TrimRight(u.Path, "/")
	if path != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return path, nil
}

// normalizeOpenAPI3 reshapes an OpenAPI 3.x document into the Swagger 2.0
// layout the rest of the package reads: the path of servers[0].url becomes
// BasePath and components.schemas becomes Definitions. A $ref of the form
// "#/components/schemas/X" resolves against Definitions because
// resolveSchema looks up the name after the last "/". Swagger 2.0 documents
// are returned unchanged.
func normalizeOpenAPI3(spec *SwaggerSpec) error {
	if !strings.HasPrefix(spec.OpenAPI, "3.") {
		return nil
	}
	spec.BasePath = ""
	if len(spec.Servers) > 0 {
		basePath, err := serverBasePath(spec.Servers[0])
		if err != nil {
			return err
		}
		spec.BasePath = basePath
	}
	spec.Definitions = spec.Components.Schemas
	return nil
}

// parseSpec decodes a Swagger 2.0 or OpenAPI 3.x YAML document.
func parseSpec(data []byte) (*SwaggerSpec, error) {
	var spec SwaggerSpec
	if err := yaml.Unmarshal(data, &spec); err != nil {
		return nil, err
	}
	if err := normalizeOpenAPI3(&spec); err != nil {
		return nil, err
	}
	return &spec, nil
}

func normalizeURL(url string) string {
	re := regexp.MustCompile(`/{2,}`)
	return re.ReplaceAllString(url, "/")
}

func normalizeURLWithProtocol(url string) string {
	parts := strings.SplitN(url, "://", 2)

	if len(parts) == 2 {
		protocol := parts[0]
		path := parts[1]

		normalizedPath := normalizeURL(path)

		return protocol + "://" + normalizedPath
	}

	return normalizeURL(url)
}

// fetchAndParseYAML retrieves a Swagger 2.0 or OpenAPI 3.x YAML document from
// a remote module and decodes it into a SwaggerSpec.
func fetchAndParseYAML(connection model.Connection, swaggerYAMLEndpoint string) (*SwaggerSpec, error) {
	url := connection.Schema + "://" + connection.Host + ":" + strconv.Itoa(int(connection.Port)) +
		"/" + swaggerYAMLEndpoint
	url = normalizeURLWithProtocol(url)

	ctx := context.Background()
	client := &http.Client{}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	if connection.Login != "" && connection.Password != "" {
		req.SetBasicAuth(connection.Login, connection.Password)
	}

	req = req.WithContext(ctx)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	// An error page decodes as an empty document, which would leave every task
	// component of the module without schemas; report the status instead.
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body := strings.TrimSpace(string(responseBody))
		if len(body) > 200 {
			body = body[:200] + "..."
		}
		return nil, fmt.Errorf("GET %s: HTTP %d: %s", url, resp.StatusCode, body)
	}

	return parseSpec(responseBody)
}

func normalizePath(path string) string {
	path = strings.TrimRight(path, "/")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return path
}

func joinPaths(basePath, endpoint string) string {
	basePath = strings.TrimRight(basePath, "/")
	endpoint = strings.TrimLeft(endpoint, "/")
	if basePath == "" {
		return "/" + endpoint
	}
	return basePath + "/" + endpoint
}

// applySchemaOverrides copies non-empty metadata fields from src onto dst.
func applySchemaOverrides(dst *SchemaModel, src SchemaModel) {
	if src.Description != "" {
		dst.Description = src.Description
	}
	if src.Default != nil {
		dst.Default = src.Default
	}
	if len(src.Enum) > 0 {
		dst.Enum = src.Enum
	}
	if src.Example != nil {
		dst.Example = src.Example
	}
}

// appendUniqueRequired returns dst plus the required field names from src
// that dst lacks. It always returns a new slice so a slice shared with the
// definitions map is never written through.
func appendUniqueRequired(dst, src []string) []string {
	if len(src) == 0 {
		return dst
	}
	out := make([]string, 0, len(dst)+len(src))
	seen := make(map[string]bool, len(dst)+len(src))
	for _, r := range dst {
		seen[r] = true
		out = append(out, r)
	}
	for _, r := range src {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

// mergeSchema combines add into base for allOf schema composition. A
// property or item schema present on both sides is merged recursively, so a
// later part that only refines a field (e.g. adds a description) keeps the
// earlier part's type and nested properties.
func mergeSchema(base, add SchemaModel) SchemaModel {
	if base.Type == "" && add.Type != "" {
		base.Type = add.Type
	}
	if len(add.Properties) > 0 {
		props := make(map[string]SchemaModel, len(base.Properties)+len(add.Properties))
		for name, prop := range base.Properties {
			props[name] = prop
		}
		for name, prop := range add.Properties {
			if existing, ok := props[name]; ok {
				prop = mergeSchema(existing, prop)
			}
			props[name] = prop
		}
		base.Properties = props
	}
	base.Required = appendUniqueRequired(base.Required, add.Required)
	if add.Items != nil {
		item := *add.Items
		if base.Items != nil {
			item = mergeSchema(*base.Items, item)
		}
		base.Items = &item
	}
	applySchemaOverrides(&base, add)
	return base
}

// cycleStub stands in for a $ref that points back into the chain being
// resolved. It keeps the definition's own type so a self-referencing array
// is not reported as an object.
func cycleStub(def, site SchemaModel) SchemaModel {
	typ := def.Type
	if typ == "" {
		if def.Items != nil {
			typ = "array"
		} else {
			typ = "object"
		}
	}
	stub := SchemaModel{Type: typ}
	applySchemaOverrides(&stub, site)
	return stub
}

// resolveSchema recursively expands $ref and allOf schemas without mutating definitions.
func resolveSchema(schema SchemaModel, definitions map[string]SchemaModel, visited map[string]bool) SchemaModel {
	if schema.Ref != "" {
		parts := strings.Split(schema.Ref, "/")
		defName := parts[len(parts)-1]
		if visited[defName] {
			return cycleStub(definitions[defName], schema)
		}
		visited[defName] = true
		defer delete(visited, defName)

		resolved := resolveSchema(definitions[defName], definitions, visited)
		applySchemaOverrides(&resolved, schema)
		resolved.Ref = ""
		resolved.AllOf = nil
		return resolved
	}

	if len(schema.AllOf) > 0 {
		merged := SchemaModel{}
		for _, entry := range schema.AllOf {
			merged = mergeSchema(merged, resolveSchema(entry, definitions, visited))
		}
		// An example or default taken from one part describes only that
		// part, so it must not stand for a schema built from several.
		if len(schema.AllOf) > 1 || len(schema.Properties) > 0 || schema.Items != nil {
			merged.Example = nil
			merged.Default = nil
		}
		// Fields written next to allOf (properties, required, items and
		// metadata) form one more part, applied last.
		own := schema
		own.AllOf = nil
		merged = mergeSchema(merged, resolveSchema(own, definitions, visited))
		if merged.Type == "" {
			if len(merged.Properties) > 0 {
				merged.Type = "object"
			} else if merged.Items != nil {
				merged.Type = "array"
			}
		}
		merged.Ref = ""
		merged.AllOf = nil
		return merged
	}

	resolved := schema
	resolved.Ref = ""
	resolved.AllOf = nil
	resolved.Properties = nil
	resolved.Items = nil

	if len(schema.Properties) > 0 {
		props := make(map[string]SchemaModel, len(schema.Properties))
		for name, prop := range schema.Properties {
			props[name] = resolveSchema(prop, definitions, visited)
		}
		resolved.Properties = props
	}
	if schema.Items != nil {
		resolvedItem := resolveSchema(*schema.Items, definitions, visited)
		resolved.Items = &resolvedItem
	}
	if resolved.Type == "" {
		if len(resolved.Properties) > 0 {
			resolved.Type = "object"
		} else if resolved.Items != nil {
			resolved.Type = "array"
		}
	}

	return resolved
}

// resolveSchemaRef recursively inlines $ref references in a schema so callers
// work with a self-contained tree. Per-property overrides (description/default/
// enum/example) from the referencing site take precedence over the referenced
// definition.
func resolveSchemaRef(ref string, definitions map[string]SchemaModel) SchemaModel {
	return resolveSchema(SchemaModel{Ref: ref}, definitions, map[string]bool{})
}

func generateExampleValue(schema SchemaModel) interface{} {
	if schema.Example != nil {
		return schema.Example
	}

	switch schema.Type {
	case "string":
		if len(schema.Enum) > 0 {
			return schema.Enum[0]
		}
		return "string"
	case "integer":
		return 0
	case "number":
		return 0.0
	case "boolean":
		return false
	case "array":
		if schema.Items != nil {
			return []interface{}{generateExampleValue(*schema.Items)}
		}
		return []interface{}{}
	case "object":
		if len(schema.Properties) > 0 {
			obj := make(map[string]interface{})
			for name, prop := range schema.Properties {
				obj[name] = generateExampleValue(prop)
			}
			return obj
		}
		return make(map[string]interface{})
	default:
		return nil
	}
}

func generateRequestBodyExample(schema SchemaModel) string {
	example := generateExampleValue(schema)
	if example == nil {
		return ""
	}

	jsonBytes, err := json.MarshalIndent(example, "", "    ")
	if err != nil {
		return ""
	}

	return string(jsonBytes)
}

// schemaToMap renders a resolved Swagger SchemaModel into a JSON-friendly map.
// Empty fields are omitted so the resulting spec keys stay terse.
func schemaToMap(schema SchemaModel) map[string]any {
	m := map[string]any{}

	typ := schema.Type
	if typ == "" {
		switch {
		case len(schema.Properties) > 0:
			typ = "object"
		case schema.Items != nil:
			typ = "array"
		}
	}
	if typ != "" {
		m["type"] = typ
	}
	if len(schema.Required) > 0 {
		m["required"] = schema.Required
	}
	if len(schema.Properties) > 0 {
		props := map[string]any{}
		for name, p := range schema.Properties {
			props[name] = schemaToMap(p)
		}
		m["properties"] = props
	}
	if schema.Items != nil {
		m["items"] = schemaToMap(*schema.Items)
	}
	if schema.Description != "" {
		m["description"] = schema.Description
	}
	if schema.Default != nil {
		m["default"] = schema.Default
	}
	if len(schema.Enum) > 0 {
		m["enum"] = schema.Enum
	}
	if schema.Example != nil {
		m["example"] = schema.Example
	}
	return m
}

// parameterToMap renders a Swagger path/query parameter into a JSON-friendly
// map. Body parameters are handled separately via schemaToMap. OpenAPI 3
// keeps type/default/enum/example under the parameter schema, so each is
// taken from there when the parameter itself leaves it empty.
func parameterToMap(p Parameter) map[string]any {
	if p.Schema != nil {
		if p.Type == "" {
			p.Type = p.Schema.Type
		}
		if p.Default == nil {
			p.Default = p.Schema.Default
		}
		if len(p.Enum) == 0 {
			p.Enum = p.Schema.Enum
		}
		if p.Example == nil {
			p.Example = p.Schema.Example
		}
	}
	m := map[string]any{}
	if p.Type != "" {
		m["type"] = p.Type
	}
	if p.Required {
		m["required"] = true
	}
	if p.Description != "" {
		m["description"] = p.Description
	}
	if p.Default != nil {
		m["default"] = p.Default
	}
	if len(p.Enum) > 0 {
		m["enum"] = p.Enum
	}
	if p.Example != nil {
		m["example"] = p.Example
	}
	return m
}

// responseBodySchema returns the Swagger 2.0 schema of a response, or for
// OpenAPI 3 the schema of its content (application/json, otherwise the first
// media type in key order).
func responseBodySchema(resp Response) *SchemaModel {
	if resp.Schema != nil {
		return resp.Schema
	}
	return mediaTypeSchema(resp.Content)
}

// successResponse picks the response that describes a successful call: the
// first 2xx in ascending status order, falling back to "default". Returns the
// response with Schema set to its body schema, and true if one with a body
// schema is found.
func successResponse(responses map[string]Response) (Response, bool) {
	// Prefer the lowest 2xx code (200 before 201 before 204...).
	best := ""
	for code, resp := range responses {
		if len(code) == 3 && code[0] == '2' && responseBodySchema(resp) != nil {
			if best == "" || code < best {
				best = code
			}
		}
	}
	if best == "" {
		if resp, ok := responses["default"]; ok && responseBodySchema(resp) != nil {
			best = "default"
		}
	}
	if best == "" {
		return Response{}, false
	}
	resp := responses[best]
	resp.Schema = responseBodySchema(resp)
	return resp, true
}

// resolveResponseSchema resolves a response body schema into a fully-expanded
// SchemaModel, following $ref and allOf for objects, arrays, and inline schemas.
func resolveResponseSchema(schema *SchemaModel, definitions map[string]SchemaModel) SchemaModel {
	if schema == nil {
		return SchemaModel{}
	}
	return resolveSchema(*schema, definitions, map[string]bool{})
}

// setBodySchema resolves a request body schema and stores it as
// body_params_schema plus a generated request_body example. An empty schema
// leaves specMap untouched.
func setBodySchema(specMap model.Spec, schema SchemaModel, definitions map[string]SchemaModel) {
	bodySchema := resolveSchema(schema, definitions, map[string]bool{})
	bodyMap := schemaToMap(bodySchema)
	if len(bodyMap) == 0 {
		return
	}
	specMap["body_params_schema"] = bodyMap
	if example := generateRequestBodyExample(bodySchema); example != "" {
		specMap["request_body"] = example
	}
}

// processEndpoint walks a SwaggerSpec, locates the target endpoint+method, and
// builds a TaskComponent of type "http" with the resolved endpoint, method,
// connection id, generated request body example, and parameter schemas
// (path_params_schema, query_params_schema, body_params_schema). Schemas are
// stored as raw maps so any swagger metadata (description/default/enum/
// example/required) is preserved without bespoke types. The body comes from
// an "in: body" parameter (Swagger 2.0) or, when there is none, from the
// OpenAPI 3 requestBody content (application/json, otherwise the first media
// type in key order).
func processEndpoint(connectionID string, spec *SwaggerSpec, targetEndpoint, targetMethod string) (*model.TaskComponent, error) {
	targetEndpoint = normalizePath(targetEndpoint)
	for path, pathItem := range spec.Paths {
		if normalizePath(path) == targetEndpoint {
			var method string
			var operation Operation

			if targetMethod != "" {
				found := false
				for m, op := range pathItem {
					if strings.EqualFold(targetMethod, m) {
						method, operation, found = m, op, true
						break
					}
				}
				if !found {
					return nil, fmt.Errorf("method %s not found for endpoint: %s",
						strings.ToUpper(targetMethod), targetEndpoint)
				}
			} else {
				if len(pathItem) > 1 {
					return nil, fmt.Errorf("multiple methods found with the same endpoint: %s"+
						" (Please specify the method from the task component example JSON file.)", targetEndpoint)
				}
				for m, op := range pathItem {
					method, operation = m, op
				}
			}

			specMap := model.Spec{
				"api_connection_id": connectionID,
				"method":            strings.ToUpper(method),
				"endpoint":          joinPaths(spec.BasePath, path),
			}

			pathSchema := map[string]any{}
			querySchema := map[string]any{}
			hasBodyParam := false

			for _, param := range operation.Parameters {
				switch param.In {
				case "path":
					pathSchema[param.Name] = parameterToMap(param)
				case "query":
					querySchema[param.Name] = parameterToMap(param)
				case "body":
					hasBodyParam = true
					if param.Schema == nil {
						continue
					}
					setBodySchema(specMap, *param.Schema, spec.Definitions)
				}
			}

			if !hasBodyParam && operation.RequestBody != nil {
				if schema := mediaTypeSchema(operation.RequestBody.Content); schema != nil {
					setBodySchema(specMap, *schema, spec.Definitions)
				}
			}

			if len(pathSchema) > 0 {
				specMap["path_params_schema"] = pathSchema
			}
			if len(querySchema) > 0 {
				specMap["query_params_schema"] = querySchema
			}

			// Response body schema of the successful call, so a query on the
			// task component exposes what fields downstream tasks can pull via
			// request_body "<task>.<jsonpath>" references.
			if resp, ok := successResponse(operation.Responses); ok {
				resolved := resolveResponseSchema(resp.Schema, spec.Definitions)
				specMap["response_schema"] = schemaToMap(resolved)
			}

			return &model.TaskComponent{
				Type: "http",
				Spec: specMap,
			}, nil
		}
	}

	return nil, fmt.Errorf("endpoint not found: %s", targetEndpoint)
}
