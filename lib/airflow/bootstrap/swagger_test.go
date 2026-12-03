package bootstrap

import (
	"encoding/json"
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
