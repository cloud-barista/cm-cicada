package bootstrap

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// sampleSwagger is a minimal Swagger 2.0 doc: one endpoint whose 200 response is
// a $ref, plus definitions the response and request bodies point at.
const sampleSwagger = `
basePath: /beetle/api
paths:
  /recommendation/infra:
    post:
      operationId: recommendInfra
      parameters:
        - in: body
          name: body
          schema:
            $ref: '#/definitions/RecommendReq'
      responses:
        "200":
          description: OK
          schema:
            $ref: '#/definitions/RecommendRes'
        "400":
          description: bad request
          schema:
            $ref: '#/definitions/ErrRes'
  /list:
    get:
      operationId: listThings
      responses:
        "200":
          description: OK
          schema:
            type: array
            items:
              $ref: '#/definitions/Thing'
  /noschema:
    get:
      operationId: noSchema
      responses:
        "204":
          description: no content
definitions:
  RecommendReq:
    type: object
    required: [region]
    properties:
      region: { type: string }
  RecommendRes:
    type: object
    properties:
      targetInfra: { type: string }
      cloudInfraModel: { $ref: '#/definitions/Model' }
  Model:
    type: object
    properties:
      id: { type: string }
  Thing:
    type: object
    properties:
      name: { type: string }
  ErrRes:
    type: object
    properties:
      message: { type: string }
`

func parseSample(t *testing.T) *SwaggerSpec {
	t.Helper()
	var spec SwaggerSpec
	if err := yaml.Unmarshal([]byte(sampleSwagger), &spec); err != nil {
		t.Fatalf("unmarshal sample swagger: %v", err)
	}
	return &spec
}

func TestProcessEndpointAddsResponseSchema(t *testing.T) {
	tc, err := processEndpoint("beetle_api", parseSample(t), "/recommendation/infra", "POST")
	if err != nil {
		t.Fatalf("processEndpoint: %v", err)
	}

	raw, ok := tc.Spec["response_schema"]
	if !ok {
		t.Fatal("spec has no response_schema")
	}
	rs, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("response_schema is %T, want map", raw)
	}
	if rs["type"] != "object" {
		t.Errorf("response_schema.type = %v, want object", rs["type"])
	}
	props, ok := rs["properties"].(map[string]any)
	if !ok {
		t.Fatalf("response_schema.properties missing/wrong type: %T", rs["properties"])
	}
	if _, ok := props["targetInfra"]; !ok {
		t.Errorf("response_schema missing targetInfra; got keys %v", keysOf(props))
	}
	// The nested $ref (cloudInfraModel -> Model) must be resolved, not left as a ref.
	nested, ok := props["cloudInfraModel"].(map[string]any)
	if !ok {
		t.Fatalf("cloudInfraModel not a resolved object: %T", props["cloudInfraModel"])
	}
	if _, ok := nested["properties"]; !ok {
		t.Errorf("cloudInfraModel $ref was not resolved: %v", nested)
	}

	// The success response is the 200, not the 400.
	if _, hasMessage := props["message"]; hasMessage {
		t.Error("response_schema picked the 400 error body instead of the 200")
	}
}

func TestProcessEndpointResponseSchemaArray(t *testing.T) {
	tc, err := processEndpoint("x", parseSample(t), "/list", "GET")
	if err != nil {
		t.Fatalf("processEndpoint: %v", err)
	}
	rs, ok := tc.Spec["response_schema"].(map[string]any)
	if !ok {
		t.Fatalf("response_schema missing/wrong type: %T", tc.Spec["response_schema"])
	}
	if rs["type"] != "array" {
		t.Errorf("response_schema.type = %v, want array", rs["type"])
	}
	items, ok := rs["items"].(map[string]any)
	if !ok {
		t.Fatalf("array response_schema has no items object: %T", rs["items"])
	}
	if _, ok := items["properties"]; !ok {
		t.Errorf("array item $ref not resolved: %v", items)
	}
}

func TestProcessEndpointNoResponseSchema(t *testing.T) {
	tc, err := processEndpoint("x", parseSample(t), "/noschema", "GET")
	if err != nil {
		t.Fatalf("processEndpoint: %v", err)
	}
	if _, ok := tc.Spec["response_schema"]; ok {
		t.Error("response_schema should be absent when the response has no body schema")
	}
}

func TestProcessEndpointResponseSchemaAllOf(t *testing.T) {
	const swaggerDoc = `
basePath: /beetle/api
paths:
  /migration/ns/{nsId}/infra:
    post:
      operationId: migrateInfra
      responses:
        "201":
          description: Created
          schema:
            $ref: '#/definitions/ApiResponseMigrateInfra'
definitions:
  ApiResponseMigrateInfra:
    type: object
    properties:
      success: { type: boolean }
      message: { type: string }
      error: { type: string }
      data:
        description: Contains the actual response data
        allOf:
          - $ref: '#/definitions/MigrateInfraResponse'
  MigrateInfraResponse:
    type: object
    properties:
      id: { type: string }
      creationErrors:
        description: Creation errors
        allOf:
          - $ref: '#/definitions/InfraCreationErrors'
      postScriptStatus:
        description: Overall post-script status
        example: Completed
        allOf:
          - $ref: '#/definitions/PostScriptStatus'
      node:
        type: array
        items:
          $ref: '#/definitions/NodeInfo'
  InfraCreationErrors:
    type: object
    properties:
      failureCount: { type: integer }
  PostScriptStatus:
    type: string
    enum: [Pending, Running, Completed]
    example: Pending
  NodeInfo:
    type: object
    properties:
      id: { type: string }
      region:
        allOf:
          - $ref: '#/definitions/RegionInfo'
  RegionInfo:
    type: object
    properties:
      region: { type: string }
      zone: { type: string }
`
	var spec SwaggerSpec
	if err := yaml.Unmarshal([]byte(swaggerDoc), &spec); err != nil {
		t.Fatalf("unmarshal swagger: %v", err)
	}

	tc, err := processEndpoint("beetle_api", &spec, "/migration/ns/{nsId}/infra", "POST")
	if err != nil {
		t.Fatalf("processEndpoint: %v", err)
	}

	rs, ok := tc.Spec["response_schema"].(map[string]any)
	if !ok {
		t.Fatalf("response_schema missing or wrong type: %T", tc.Spec["response_schema"])
	}
	props, ok := rs["properties"].(map[string]any)
	if !ok {
		t.Fatalf("response_schema.properties missing or wrong type: %T", rs["properties"])
	}

	data, ok := props["data"].(map[string]any)
	if !ok {
		t.Fatalf("data missing or wrong type: %T", props["data"])
	}
	if data["type"] != "object" {
		t.Errorf("data.type = %v, want object", data["type"])
	}
	if data["description"] != "Contains the actual response data" {
		t.Errorf("data.description = %v, want preserved description", data["description"])
	}
	dataProps, ok := data["properties"].(map[string]any)
	if !ok {
		t.Fatalf("data.properties missing or wrong type: %T", data["properties"])
	}
	if _, ok := dataProps["id"]; !ok {
		t.Errorf("data.properties missing id; got %v", keysOf(dataProps))
	}

	creationErrors, ok := dataProps["creationErrors"].(map[string]any)
	if !ok {
		t.Fatalf("creationErrors missing or wrong type: %T", dataProps["creationErrors"])
	}
	if _, ok := creationErrors["properties"].(map[string]any); !ok {
		t.Errorf("creationErrors.properties not resolved: %v", creationErrors)
	}

	postScriptStatus, ok := dataProps["postScriptStatus"].(map[string]any)
	if !ok {
		t.Fatalf("postScriptStatus missing or wrong type: %T", dataProps["postScriptStatus"])
	}
	if postScriptStatus["type"] != "string" {
		t.Errorf("postScriptStatus.type = %v, want string", postScriptStatus["type"])
	}
	if postScriptStatus["example"] != "Completed" {
		t.Errorf("postScriptStatus.example = %v, want Completed", postScriptStatus["example"])
	}

	node, ok := dataProps["node"].(map[string]any)
	if !ok {
		t.Fatalf("node missing or wrong type: %T", dataProps["node"])
	}
	nodeItems, ok := node["items"].(map[string]any)
	if !ok {
		t.Fatalf("node.items missing or wrong type: %T", node["items"])
	}
	nodeProps, ok := nodeItems["properties"].(map[string]any)
	if !ok {
		t.Fatalf("node.items.properties missing or wrong type: %T", nodeItems["properties"])
	}
	region, ok := nodeProps["region"].(map[string]any)
	if !ok {
		t.Fatalf("node.items.properties.region missing or wrong type: %T", nodeProps["region"])
	}
	if _, ok := region["properties"].(map[string]any); !ok {
		t.Errorf("node.items.properties.region.properties not resolved: %v", region)
	}
}

func TestProcessEndpointResponseSchemaTopLevelAllOf(t *testing.T) {
	const swaggerDoc = `
basePath: /api
paths:
  /combined:
    get:
      operationId: getCombined
      responses:
        "200":
          description: OK
          schema:
            allOf:
              - $ref: '#/definitions/BaseObj'
              - type: object
                properties:
                  extra: { type: string }
definitions:
  BaseObj:
    type: object
    properties:
      id: { type: string }
`
	var spec SwaggerSpec
	if err := yaml.Unmarshal([]byte(swaggerDoc), &spec); err != nil {
		t.Fatalf("unmarshal swagger: %v", err)
	}

	tc, err := processEndpoint("x", &spec, "/combined", "GET")
	if err != nil {
		t.Fatalf("processEndpoint: %v", err)
	}

	rs, ok := tc.Spec["response_schema"].(map[string]any)
	if !ok {
		t.Fatalf("response_schema missing or wrong type: %T", tc.Spec["response_schema"])
	}
	if rs["type"] != "object" {
		t.Errorf("response_schema.type = %v, want object", rs["type"])
	}
	props, ok := rs["properties"].(map[string]any)
	if !ok {
		t.Fatalf("response_schema.properties missing or wrong type: %T", rs["properties"])
	}
	if _, ok := props["id"]; !ok {
		t.Errorf("missing id from BaseObj; got %v", keysOf(props))
	}
	if _, ok := props["extra"]; !ok {
		t.Errorf("missing extra from inline allOf schema; got %v", keysOf(props))
	}
}

func TestResolveSchemaCycleAndSharedRef(t *testing.T) {
	defs := map[string]SchemaModel{
		"Node": {
			Type: "object",
			Properties: map[string]SchemaModel{
				"name": {Type: "string"},
				"next": {Ref: "#/definitions/Node"},
				"child": {
					AllOf: []SchemaModel{
						{Ref: "#/definitions/Node"},
					},
				},
			},
		},
		"Shared": {
			Type: "object",
			Properties: map[string]SchemaModel{
				"code": {Type: "string"},
			},
		},
		"Parent": {
			Type: "object",
			Properties: map[string]SchemaModel{
				"primary":   {Ref: "#/definitions/Shared"},
				"secondary": {AllOf: []SchemaModel{{Ref: "#/definitions/Shared"}}},
			},
		},
	}

	nodeResolved := resolveSchemaRef("#/definitions/Node", defs)
	if nodeResolved.Type != "object" {
		t.Fatalf("nodeResolved.Type = %v, want object", nodeResolved.Type)
	}
	if _, ok := nodeResolved.Properties["name"]; !ok {
		t.Error("nodeResolved missing name")
	}
	if next, ok := nodeResolved.Properties["next"]; !ok || next.Type != "object" {
		t.Errorf("self-ref next = %+v, want object placeholder", next)
	}
	if child, ok := nodeResolved.Properties["child"]; !ok || child.Type != "object" {
		t.Errorf("self-ref child = %+v, want object placeholder", child)
	}

	parentResolved := resolveSchemaRef("#/definitions/Parent", defs)
	primary := parentResolved.Properties["primary"]
	secondary := parentResolved.Properties["secondary"]
	if _, ok := primary.Properties["code"]; !ok {
		t.Errorf("primary Shared ref was not expanded: %+v", primary)
	}
	if _, ok := secondary.Properties["code"]; !ok {
		t.Errorf("secondary Shared allOf ref was not expanded: %+v", secondary)
	}
}

func keysOf(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

func TestProcessEndpointBodySchema(t *testing.T) {
	const swaggerDoc = `
basePath: /api
paths:
  /sibling:
    post:
      parameters:
        - in: body
          name: body
          schema:
            allOf:
              - $ref: '#/definitions/Base'
            properties:
              extra: { type: string }
            required: [extra]
  /multi:
    post:
      parameters:
        - in: body
          name: body
          schema:
            allOf:
              - $ref: '#/definitions/WithExample'
              - $ref: '#/definitions/Other'
  /single:
    post:
      parameters:
        - in: body
          name: body
          schema:
            allOf:
              - $ref: '#/definitions/WithExample'
  /array:
    post:
      parameters:
        - in: body
          name: body
          schema:
            type: array
            items: { $ref: '#/definitions/Base' }
definitions:
  Base:
    type: object
    properties:
      base: { type: string }
  WithExample:
    type: object
    example: { a: 1 }
    properties:
      a: { type: integer }
  Other:
    type: object
    required: [b]
    properties:
      b: { type: string }
`
	var spec SwaggerSpec
	if err := yaml.Unmarshal([]byte(swaggerDoc), &spec); err != nil {
		t.Fatalf("unmarshal swagger: %v", err)
	}

	body := func(endpoint string) (map[string]any, map[string]any) {
		t.Helper()
		tc, err := processEndpoint("x", &spec, endpoint, "POST")
		if err != nil {
			t.Fatalf("%s: processEndpoint: %v", endpoint, err)
		}
		schema, ok := tc.Spec["body_params_schema"].(map[string]any)
		if !ok {
			t.Fatalf("%s: body_params_schema missing or wrong type: %T", endpoint, tc.Spec["body_params_schema"])
		}
		raw, ok := tc.Spec["request_body"].(string)
		if !ok {
			t.Fatalf("%s: request_body missing or wrong type: %T", endpoint, tc.Spec["request_body"])
		}
		var example any
		if err := json.Unmarshal([]byte(raw), &example); err != nil {
			t.Fatalf("%s: request_body is not JSON: %v", endpoint, err)
		}
		obj, _ := example.(map[string]any)
		return schema, obj
	}

	// Fields written next to allOf are kept.
	schema, example := body("/sibling")
	props, _ := schema["properties"].(map[string]any)
	for _, name := range []string{"base", "extra"} {
		if _, ok := props[name]; !ok {
			t.Errorf("/sibling: body_params_schema missing %s; got %v", name, keysOf(props))
		}
		if _, ok := example[name]; !ok {
			t.Errorf("/sibling: request_body missing %s; got %v", name, example)
		}
	}
	if req, _ := schema["required"].([]string); len(req) != 1 || req[0] != "extra" {
		t.Errorf("/sibling: required = %v, want [extra]", schema["required"])
	}

	// One part's example does not stand for the whole merged schema.
	schema, example = body("/multi")
	if _, ok := schema["example"]; ok {
		t.Errorf("/multi: merged schema kept one part's example: %v", schema["example"])
	}
	for _, name := range []string{"a", "b"} {
		if _, ok := example[name]; !ok {
			t.Errorf("/multi: request_body missing %s; got %v", name, example)
		}
	}

	// With a single part the part's example still applies.
	if _, example = body("/single"); example["a"] != float64(1) {
		t.Errorf("/single: request_body = %v, want the definition example {a: 1}", example)
	}

	// An inline array body is no longer skipped.
	tc, err := processEndpoint("x", &spec, "/array", "POST")
	if err != nil {
		t.Fatalf("/array: processEndpoint: %v", err)
	}
	arr, ok := tc.Spec["body_params_schema"].(map[string]any)
	if !ok || arr["type"] != "array" {
		t.Fatalf("/array: body_params_schema = %v, want an array schema", tc.Spec["body_params_schema"])
	}
	if items, _ := arr["items"].(map[string]any); items == nil {
		t.Errorf("/array: items not resolved: %v", arr)
	} else if p, _ := items["properties"].(map[string]any); p["base"] == nil {
		t.Errorf("/array: items missing base from Base: %v", items)
	}
}

func TestResolveSchemaAllOfMergesSameProperty(t *testing.T) {
	defs := map[string]SchemaModel{
		"Base": {
			Type:     "object",
			Required: []string{"status"},
			Properties: map[string]SchemaModel{
				"status": {Type: "string", Enum: []string{"on", "off"}},
			},
		},
	}
	got := resolveSchema(SchemaModel{AllOf: []SchemaModel{
		{Ref: "#/definitions/Base"},
		{Properties: map[string]SchemaModel{"status": {Description: "override"}}, Required: []string{"extra"}},
	}}, defs, map[string]bool{})

	status := got.Properties["status"]
	if status.Type != "string" || len(status.Enum) != 2 || status.Description != "override" {
		t.Errorf("status = %+v, want type string, enum kept and description override", status)
	}
	if want := []string{"status"}; len(defs["Base"].Required) != 1 || defs["Base"].Required[0] != want[0] {
		t.Errorf("definitions mutated: Base.Required = %v", defs["Base"].Required)
	}
	if _, ok := defs["Base"].Properties["status"]; !ok || defs["Base"].Properties["status"].Description != "" {
		t.Errorf("definitions mutated: Base.status = %+v", defs["Base"].Properties["status"])
	}
}

func TestResolveSchemaSelfReferencingArray(t *testing.T) {
	defs := map[string]SchemaModel{
		"List": {Type: "array", Items: &SchemaModel{Ref: "#/definitions/List"}},
	}
	got := resolveSchemaRef("#/definitions/List", defs)
	if got.Type != "array" || got.Items == nil || got.Items.Type != "array" {
		t.Errorf("List = %+v (items %+v), want array of array", got, got.Items)
	}
}

// tumblebugInfraDynamicFixture is a trimmed copy of the cb-tumblebug v0.14.0
// OpenAPI 3.0.1 document: POST /ns/{nsId}/infraDynamic and the schemas it uses.
const tumblebugInfraDynamicFixture = "testdata/tumblebug_v0.14.0_infra_dynamic.yaml"

func mustParseSpec(t *testing.T, doc string) *SwaggerSpec {
	t.Helper()
	spec, err := parseSpec([]byte(doc))
	if err != nil {
		t.Fatalf("parseSpec: %v", err)
	}
	return spec
}

func mapAt(t *testing.T, m map[string]any, keys ...string) map[string]any {
	t.Helper()
	cur := m
	for _, k := range keys {
		next, ok := cur[k].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or wrong type %T in %v", strings.Join(keys, "."), cur[k], keysOf(cur))
		}
		cur = next
	}
	return cur
}

func TestOpenAPI3TumblebugInfraDynamic(t *testing.T) {
	raw, err := os.ReadFile(tumblebugInfraDynamicFixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	spec, err := parseSpec(raw)
	if err != nil {
		t.Fatalf("parseSpec: %v", err)
	}
	if spec.BasePath != "/tumblebug" {
		t.Fatalf("BasePath = %q, want /tumblebug", spec.BasePath)
	}
	if _, ok := spec.Definitions["model.InfraDynamicReq"]; !ok {
		t.Fatalf("components.schemas not copied into Definitions; got %d entries", len(spec.Definitions))
	}

	descRaw, err := os.ReadFile("../example/task_component/tumblebug_infra_dynamic.json")
	if err != nil {
		t.Fatalf("read descriptor: %v", err)
	}
	var desc ConfigFile
	if err := json.Unmarshal(descRaw, &desc); err != nil {
		t.Fatalf("descriptor: %v", err)
	}
	endpoint, _ := desc.Spec["endpoint"].(string)
	method, _ := desc.Spec["method"].(string)

	// The descriptor endpoint may be written with or without the base path;
	// buildTaskComponentV2 trims spec.BasePath before processEndpoint.
	for _, given := range []string{endpoint, "/tumblebug" + endpoint} {
		tc, err := processEndpoint("tumblebug_api", spec, strings.TrimPrefix(given, spec.BasePath), method)
		if err != nil {
			t.Fatalf("%s: processEndpoint: %v", given, err)
		}
		if got := tc.Spec["endpoint"]; got != "/tumblebug/ns/{nsId}/infraDynamic" {
			t.Errorf("%s: endpoint = %v, want /tumblebug/ns/{nsId}/infraDynamic", given, got)
		}
		if got := tc.Spec["method"]; got != "POST" {
			t.Errorf("%s: method = %v, want POST", given, got)
		}
	}

	tc, err := processEndpoint("tumblebug_api", spec, endpoint, method)
	if err != nil {
		t.Fatalf("processEndpoint: %v", err)
	}

	body, ok := tc.Spec["body_params_schema"].(map[string]any)
	if !ok {
		t.Fatalf("body_params_schema missing or wrong type: %T", tc.Spec["body_params_schema"])
	}
	bodyProps := mapAt(t, body, "properties")
	for _, name := range []string{"name", "nodeGroups", "description", "label", "systemLabel",
		"initScript", "postScript", "policyOnPartialFailure", "sgTemplateId", "vNetTemplateId"} {
		if _, ok := bodyProps[name]; !ok {
			t.Errorf("body_params_schema missing %s; got %v", name, keysOf(bodyProps))
		}
	}
	if len(bodyProps) != 10 {
		t.Errorf("body_params_schema has %d properties, want 10: %v", len(bodyProps), keysOf(bodyProps))
	}
	if req, _ := body["required"].([]string); !reflect.DeepEqual(req, []string{"name", "nodeGroups"}) {
		t.Errorf("body required = %v, want [name nodeGroups]", body["required"])
	}
	nodeGroupItem := mapAt(t, bodyProps, "nodeGroups", "items")
	if req, _ := nodeGroupItem["required"].([]string); !reflect.DeepEqual(req, []string{"imageId", "specId"}) {
		t.Errorf("nodeGroups.items.required = %v, want [imageId specId]", nodeGroupItem["required"])
	}
	// Property-level allOf: initScript is {type: object, allOf: [$ref InitScriptReq]}.
	initScript := mapAt(t, bodyProps, "initScript")
	if initScript["type"] != "object" || initScript["description"] == nil {
		t.Errorf("initScript = %v, want object with its own description", initScript)
	}
	if _, ok := initScript["properties"].(map[string]any); !ok {
		t.Errorf("initScript allOf $ref not resolved: %v", initScript)
	}

	rawBody, ok := tc.Spec["request_body"].(string)
	if !ok {
		t.Fatalf("request_body missing or wrong type: %T", tc.Spec["request_body"])
	}
	var example map[string]any
	if err := json.Unmarshal([]byte(rawBody), &example); err != nil {
		t.Fatalf("request_body is not JSON: %v", err)
	}
	for _, name := range []string{"name", "nodeGroups"} {
		if _, ok := example[name]; !ok {
			t.Errorf("request_body missing %s; got %v", name, keysOf(example))
		}
	}

	resp, ok := tc.Spec["response_schema"].(map[string]any)
	if !ok {
		t.Fatalf("response_schema missing or wrong type: %T", tc.Spec["response_schema"])
	}
	if resp["type"] != "object" {
		t.Errorf("response_schema.type = %v, want object", resp["type"])
	}
	respProps := mapAt(t, resp, "properties")
	for _, name := range []string{"id", "uid", "name", "status", "node", "newNodeList",
		"creationErrors", "postScriptStatus", "postScriptRequestId", "statusCount"} {
		if _, ok := respProps[name]; !ok {
			t.Errorf("response_schema missing InfraInfo.%s; got %v", name, keysOf(respProps))
		}
	}
	if _, ok := respProps["message"]; ok {
		t.Error("response_schema picked an error body (SimpleMsg) instead of the 200 InfraInfo")
	}
	// postScriptStatus is {type: object, example: Completed, allOf: [$ref PostScriptStatus]}
	// where PostScriptStatus is a string enum.
	pss := mapAt(t, respProps, "postScriptStatus")
	if pss["type"] != "string" || pss["example"] != "Completed" {
		t.Errorf("postScriptStatus = %v, want type string with example Completed", pss)
	}
	if enum, _ := pss["enum"].([]string); len(enum) == 0 {
		t.Errorf("postScriptStatus enum not taken from PostScriptStatus: %v", pss)
	}

	nsID := mapAt(t, tc.Spec["path_params_schema"].(map[string]any), "nsId")
	if nsID["type"] != "string" || nsID["default"] != "default" || nsID["required"] != true {
		t.Errorf("path nsId = %v, want type string, default \"default\", required", nsID)
	}
	query, ok := tc.Spec["query_params_schema"].(map[string]any)
	if !ok {
		t.Fatalf("query_params_schema missing or wrong type: %T", tc.Spec["query_params_schema"])
	}
	if option := mapAt(t, query, "option"); !reflect.DeepEqual(option["enum"], []string{"hold"}) || option["type"] != "string" {
		t.Errorf("query option = %v, want type string with enum [hold]", option)
	}
	if async := mapAt(t, query, "postScriptAsync"); async["default"] != "false" {
		t.Errorf("query postScriptAsync = %v, want default \"false\"", async)
	}
	if len(query) != 2 {
		t.Errorf("query_params_schema = %v, want only option and postScriptAsync (headers are not query params)", keysOf(query))
	}
}

func TestOpenAPI3ServerBasePath(t *testing.T) {
	cases := []struct {
		name    string
		servers string
		want    string
	}{
		{"relative", "servers:\n  - url: /tumblebug\n", "/tumblebug"},
		{"relative trailing slash", "servers:\n  - url: /tumblebug/\n", "/tumblebug"},
		{"relative without leading slash", "servers:\n  - url: tumblebug\n", "/tumblebug"},
		{"root", "servers:\n  - url: /\n", ""},
		{"absolute", "servers:\n  - url: http://localhost:1323/tumblebug\n", "/tumblebug"},
		{"absolute without path", "servers:\n  - url: https://api.example.com\n", ""},
		{"first server wins", "servers:\n  - url: /first\n  - url: /second\n", "/first"},
		{"variables", `servers:
  - url: '{scheme}://{host}:{port}/{base}/v{major}'
    variables:
      scheme: { default: https }
      host: { default: api.example.com }
      port: { default: "8443" }
      base: { default: tumblebug }
      major: { default: "1" }
`, "/tumblebug/v1"},
		{"no servers", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spec := mustParseSpec(t, "openapi: 3.0.1\n"+c.servers+"paths: {}\n")
			if spec.BasePath != c.want {
				t.Errorf("BasePath = %q, want %q", spec.BasePath, c.want)
			}
		})
	}

	// Swagger 2.0 keeps its basePath and definitions as written.
	spec := mustParseSpec(t, sampleSwagger)
	if spec.BasePath != "/beetle/api" || len(spec.Definitions) != 5 {
		t.Errorf("2.0 spec changed by parseSpec: basePath %q, %d definitions", spec.BasePath, len(spec.Definitions))
	}
}

func TestOpenAPI3RequestBodyResponseAndParameters(t *testing.T) {
	spec := mustParseSpec(t, `
openapi: 3.0.1
servers:
  - url: /api
paths:
  /upload/{id}:
    post:
      parameters:
        - name: id
          in: path
          required: true
          schema: { type: integer, example: 7 }
        - name: mode
          in: query
          schema: { type: string, enum: [fast, safe], default: safe }
        - name: legacy
          in: query
          type: boolean
          default: true
          schema: { type: string, default: ignored }
      requestBody:
        required: true
        content:
          multipart/form-data:
            schema:
              type: object
              required: [file, path]
              properties:
                path: { type: string, default: /home/cb-user/ }
                file: { type: string, format: binary }
      responses:
        "200":
          description: OK
          content:
            application/x-json-stream:
              schema: { $ref: '#/components/schemas/Event' }
  /download:
    post:
      requestBody:
        content:
          application/cbor:
            schema: { $ref: '#/components/schemas/Other' }
          application/json:
            schema: { $ref: '#/components/schemas/Wrapper' }
      responses:
        "200":
          description: OK
          content:
            application/cbor:
              schema: { type: string, format: binary }
            application/octet-stream:
              schema: { type: string, format: binary }
            application/json:
              schema: { $ref: '#/components/schemas/Wrapper' }
  /firstmedia:
    post:
      requestBody:
        content:
          text/plain:
            schema: { $ref: '#/components/schemas/Other' }
          application/xml:
            schema: { $ref: '#/components/schemas/Event' }
      responses:
        default:
          description: fallback
          content:
            application/json:
              schema: { $ref: '#/components/schemas/Other' }
  /bodyparam:
    post:
      parameters:
        - in: body
          name: body
          schema: { $ref: '#/components/schemas/Other' }
      requestBody:
        content:
          application/json:
            schema: { $ref: '#/components/schemas/Event' }
      responses:
        "204":
          description: no content
components:
  schemas:
    Status:
      type: string
      enum: [Pending, Done]
    Wrapper:
      type: object
      properties:
        status:
          type: object
          description: wrapped status
          allOf:
            - $ref: '#/components/schemas/Status'
        inner:
          type: object
          allOf:
            - $ref: '#/components/schemas/Other'
    Other:
      type: object
      properties:
        other: { type: string }
    Event:
      type: object
      properties:
        event: { type: string }
`)
	if spec.BasePath != "/api" {
		t.Fatalf("BasePath = %q, want /api", spec.BasePath)
	}

	get := func(endpoint string) map[string]any {
		t.Helper()
		tc, err := processEndpoint("x", spec, endpoint, "POST")
		if err != nil {
			t.Fatalf("%s: processEndpoint: %v", endpoint, err)
		}
		return tc.Spec
	}

	// A multipart-only request body is used because there is no JSON entry.
	upload := get("/upload/{id}")
	if upload["endpoint"] != "/api/upload/{id}" {
		t.Errorf("/upload endpoint = %v", upload["endpoint"])
	}
	body := mapAt(t, upload, "body_params_schema")
	props := mapAt(t, body, "properties")
	if _, ok := props["file"]; !ok {
		t.Errorf("/upload body missing file; got %v", keysOf(props))
	}
	if req, _ := body["required"].([]string); !reflect.DeepEqual(req, []string{"file", "path"}) {
		t.Errorf("/upload body required = %v, want [file path]", body["required"])
	}
	if mapAt(t, upload, "response_schema", "properties")["event"] == nil {
		t.Errorf("/upload response_schema not taken from x-json-stream content: %v", upload["response_schema"])
	}
	id := mapAt(t, upload, "path_params_schema", "id")
	if id["type"] != "integer" || id["example"] != 7 || id["required"] != true {
		t.Errorf("/upload path id = %v, want type integer, example 7, required", id)
	}
	mode := mapAt(t, upload, "query_params_schema", "mode")
	if mode["type"] != "string" || mode["default"] != "safe" || !reflect.DeepEqual(mode["enum"], []string{"fast", "safe"}) {
		t.Errorf("/upload query mode = %v, want schema type/default/enum", mode)
	}
	legacy := mapAt(t, upload, "query_params_schema", "legacy")
	if legacy["type"] != "boolean" || legacy["default"] != true {
		t.Errorf("/upload query legacy = %v, want top-level type boolean and default true kept", legacy)
	}

	// application/json is preferred over other media types for body and
	// response, even when another key sorts before it.
	download := get("/download")
	bodyProps := mapAt(t, download, "body_params_schema", "properties")
	if _, ok := bodyProps["status"]; !ok {
		t.Errorf("/download body not taken from application/json: %v", keysOf(bodyProps))
	}
	respProps := mapAt(t, download, "response_schema", "properties")
	status := mapAt(t, respProps, "status")
	if status["type"] != "string" || status["description"] != "wrapped status" ||
		!reflect.DeepEqual(status["enum"], []string{"Pending", "Done"}) {
		t.Errorf("/download status = %v, want string enum from Status with the wrapping description", status)
	}
	if mapAt(t, respProps, "inner", "properties")["other"] == nil {
		t.Errorf("/download inner allOf $ref not resolved: %v", respProps["inner"])
	}

	// Without application/json the first media type in key order is used, and
	// the "default" response is the fallback.
	first := get("/firstmedia")
	if mapAt(t, first, "body_params_schema", "properties")["event"] == nil {
		t.Errorf("/firstmedia body not taken from application/xml (first key): %v", first["body_params_schema"])
	}
	if mapAt(t, first, "response_schema", "properties")["other"] == nil {
		t.Errorf("/firstmedia response_schema not taken from default: %v", first["response_schema"])
	}

	// An "in: body" parameter takes precedence over requestBody.
	bp := get("/bodyparam")
	if mapAt(t, bp, "body_params_schema", "properties")["other"] == nil {
		t.Errorf("/bodyparam body not taken from the in: body parameter: %v", bp["body_params_schema"])
	}
	if _, ok := bp["response_schema"]; ok {
		t.Errorf("/bodyparam response_schema should be absent for a 204 without content: %v", bp["response_schema"])
	}
}

func TestPathItemIgnoresNonMethodKeys(t *testing.T) {
	spec := mustParseSpec(t, `
swagger: "2.0"
basePath: /api
paths:
  /items/{id}:
    summary: one item
    description: path-level description
    servers:
      - url: /other
    x-extension: { a: 1 }
    parameters:
      - in: path
        name: id
        required: true
        type: string
        description: shared id
      - in: query
        name: verbose
        type: boolean
    get:
      parameters:
        - in: path
          name: id
          required: true
          type: string
          description: own id
      responses:
        "200": { description: OK }
    post:
      responses:
        "200": { description: OK }
`)
	item := spec.Paths["/items/{id}"]
	if len(item) != 2 {
		t.Fatalf("path item keys = %v, want only get and post", item)
	}

	tc, err := processEndpoint("x", spec, "/items/{id}", "GET")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	if got := mapAt(t, tc.Spec, "path_params_schema", "id")["description"]; got != "own id" {
		t.Errorf("GET id description = %v, want the operation's own parameter", got)
	}
	if mapAt(t, tc.Spec, "query_params_schema")["verbose"] == nil {
		t.Errorf("GET missing path-level query parameter verbose: %v", tc.Spec["query_params_schema"])
	}

	tc, err = processEndpoint("x", spec, "/items/{id}", "POST")
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	if got := mapAt(t, tc.Spec, "path_params_schema", "id")["description"]; got != "shared id" {
		t.Errorf("POST id description = %v, want the path-level parameter", got)
	}
}

func TestProcessEndpointMethodSelection(t *testing.T) {
	spec := mustParseSpec(t, `
paths:
  /one:
    get:
      responses:
        "200": { description: OK }
  /two:
    get:
      responses:
        "200": { description: OK }
    post:
      responses:
        "200": { description: OK }
`)
	cases := []struct {
		endpoint, method string
		want             string
		wantErr          string
	}{
		{"/one", "POST", "", "method POST not found for endpoint: /one"},
		{"/two", "PUT", "", "method PUT not found for endpoint: /two"},
		{"/two", "", "", "multiple methods found with the same endpoint: /two"},
		{"/one", "", "GET", ""},
		{"/two", "post", "POST", ""},
		{"/two", "GET", "GET", ""},
	}
	for _, c := range cases {
		// Repeat so a map-order dependent pick would show up.
		for i := 0; i < 20; i++ {
			tc, err := processEndpoint("x", spec, c.endpoint, c.method)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("%s %q: err = %v, want %q", c.endpoint, c.method, err, c.wantErr)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s %q: %v", c.endpoint, c.method, err)
			}
			if tc.Spec["method"] != c.want {
				t.Fatalf("%s %q: method = %v, want %s", c.endpoint, c.method, tc.Spec["method"], c.want)
			}
		}
	}
}
