package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/idempotency"
	"gocms/api/openapi"
)

var secretResponseFields = map[string]bool{
	"token":         true,
	"secret":        true,
	"password":      true,
	"access_token":  true,
	"refresh_token": true,
	"upload_url":    true,
}

// The OpenAPI response is the contract that tells whether a create returns a
// one-time secret; noReplayCreateRoutes is the runtime marker that keeps
// that body out of idempotent storage.
func TestSecretReturningIdempotentRoutesAreMarkedNoReplay(t *testing.T) {
	var spec map[string]any
	if err := json.Unmarshal(openapi.Admin, &spec); err != nil {
		t.Fatalf("decode admin OpenAPI spec: %v", err)
	}

	found := map[string]bool{}
	for _, route := range New(Deps{}).GetRoutes() {
		if route.Method != fiber.MethodPost || !strings.HasPrefix(route.Path, "/api/v1/admin/") {
			continue
		}
		operation := openAPIOperation(spec, route.Path)
		if operation == nil || !operationHasIdempotencyKey(spec, operation) {
			continue
		}
		returnsSecret := operationReturnsSecret(spec, operation)
		marked := noReplayCreateRoute(route.Method, route.Path)
		if returnsSecret != marked {
			t.Errorf("%s %s returnsSecret = %v, no-replay marker = %v", route.Method, route.Path, returnsSecret, marked)
		}
		if returnsSecret {
			found[route.Path] = true
		}
	}
	for _, path := range []string{"/api/v1/admin/media/uploads", "/api/v1/admin/tokens"} {
		if !found[path] {
			t.Errorf("%s did not scan as a secret-returning idempotent route", path)
		}
	}
}

func openAPIOperation(spec map[string]any, routePath string) map[string]any {
	paths, _ := spec["paths"].(map[string]any)
	pathItem, _ := paths[openAPIPath(routePath)].(map[string]any)
	operation, _ := pathItem["post"].(map[string]any)
	return operation
}

func openAPIPath(routePath string) string {
	parts := strings.Split(routePath, "/")
	for i, part := range parts {
		if strings.HasPrefix(part, ":") {
			parts[i] = "{" + part[1:] + "}"
		}
	}
	return strings.Join(parts, "/")
}

func operationHasIdempotencyKey(spec map[string]any, operation map[string]any) bool {
	parameters, _ := operation["parameters"].([]any)
	for _, value := range parameters {
		parameter, _ := value.(map[string]any)
		parameter = resolveOpenAPIRef(spec, parameter, map[string]bool{})
		if parameter["name"] == idempotency.Header && parameter["in"] == "header" {
			return true
		}
	}
	return false
}

func operationReturnsSecret(spec map[string]any, operation map[string]any) bool {
	responses, _ := operation["responses"].(map[string]any)
	for code, value := range responses {
		if len(code) != 3 || code[0] != '2' {
			continue
		}
		response, _ := value.(map[string]any)
		response = resolveOpenAPIRef(spec, response, map[string]bool{})
		content, _ := response["content"].(map[string]any)
		for _, mediaValue := range content {
			mediaType, _ := mediaValue.(map[string]any)
			schema, _ := mediaType["schema"].(map[string]any)
			if schemaHasSecretField(spec, schema, map[string]bool{}) {
				return true
			}
		}
	}
	return false
}

func schemaHasSecretField(spec map[string]any, schema map[string]any, seen map[string]bool) bool {
	schema = resolveOpenAPIRef(spec, schema, seen)
	if schema == nil {
		return false
	}
	properties, _ := schema["properties"].(map[string]any)
	for name, value := range properties {
		if secretResponseFields[name] {
			return true
		}
		child, _ := value.(map[string]any)
		if schemaHasSecretField(spec, child, seen) {
			return true
		}
	}
	for _, key := range []string{"items", "additionalProperties"} {
		child, _ := schema[key].(map[string]any)
		if schemaHasSecretField(spec, child, seen) {
			return true
		}
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf"} {
		children, _ := schema[key].([]any)
		for _, value := range children {
			child, _ := value.(map[string]any)
			if schemaHasSecretField(spec, child, seen) {
				return true
			}
		}
	}
	return false
}

func resolveOpenAPIRef(spec map[string]any, node map[string]any, seen map[string]bool) map[string]any {
	for {
		if node == nil {
			return nil
		}
		ref, _ := node["$ref"].(string)
		if ref == "" {
			return node
		}
		if seen[ref] {
			return nil
		}
		seen[ref] = true
		if !strings.HasPrefix(ref, "#/") {
			return nil
		}
		var current any = spec
		for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
			level, _ := current.(map[string]any)
			if level == nil {
				return nil
			}
			current = level[part]
		}
		node, _ = current.(map[string]any)
	}
}
