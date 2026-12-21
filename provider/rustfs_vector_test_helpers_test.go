// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

// vectorTestRoutes prepends the healthinfo answer CheckFeature reads before a
// gated S3 Vectors call. A 1.0.7 version produces the version-aware refusal.
func vectorTestRoutes(version string, routes ...requestRoute) []requestRoute {
	return append([]requestRoute{{
		method:       http.MethodGet,
		pathContains: "/rustfs/admin/v3/healthinfo",
		status:       http.StatusOK,
		body:         `{"version":"` + version + `"}`,
	}}, routes...)
}

func vectorRoutes(routes ...requestRoute) []requestRoute {
	return vectorTestRoutes("refs/tags/1.1.0", routes...)
}

// vectorErrorBody renders the REST-JSON error envelope RustFS 1.1.0 service
// gateways return: {"__type":"<Code>","message":"..."} with an optional fieldList.
func vectorErrorBody(code, message string, fields ...map[string]string) string {
	body := map[string]any{"__type": code, "message": message}
	if len(fields) > 0 {
		body["fieldList"] = fields
	}
	encoded, _ := json.Marshal(body)
	return string(encoded)
}

// vectorRoute returns a JSON route answer.
func vectorRoute(method, pathContains string, status int, body string) requestRoute {
	return requestRoute{method: method, pathContains: pathContains, status: status, body: body}
}

// vectorPolicyResponse encodes a GetVectorBucketPolicy response carrying
// policy verbatim as a JSON string.
func vectorPolicyResponse(policy string) string {
	encoded, _ := json.Marshal(map[string]string{"policy": policy})
	return string(encoded)
}

func testStringMapValue(t *testing.T, values map[string]string) types.Map {
	t.Helper()
	value, diags := types.MapValueFrom(context.Background(), types.StringType, values)
	requireNoDiagnostics(t, diags)
	return value
}

// operationLines returns the recorder's request lines except the healthinfo
// probe CheckFeature issues first.
func operationLines(lines []string) []string {
	var filtered []string
	for _, line := range lines {
		if strings.Contains(line, "/admin/v3/healthinfo") {
			continue
		}
		filtered = append(filtered, line)
	}
	return filtered
}
