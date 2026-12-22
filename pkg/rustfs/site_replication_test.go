// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestSiteReplicationAdd(t *testing.T) {
	var gotPath, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotBody = readRequestBody(r)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	site := SiteReplicationSite{
		Name:          "peer",
		Endpoint:      "http://localhost:9002",
		AccessKey:     "peeradmin",
		SecretKey:     "peersecret",
		SkipTLSVerify: false,
	}
	if err := c.SiteReplicationAdd(context.Background(), site); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(gotPath, "/site-replication/add") {
		t.Errorf("wrong path: %s", gotPath)
	}
	// The body is never printed on failure: it carries the peer credentials.
	if !strings.Contains(gotBody, `"endpoints":"http://localhost:9002"`) {
		t.Error("add body must carry the endpoint in its \"endpoints\" field")
	}
	if !strings.Contains(gotBody, `"accessKey":"peeradmin"`) {
		t.Error("add body must carry the peer access key (value redacted)")
	}
	var payload []SiteReplicationSite
	if err := json.Unmarshal([]byte(gotBody), &payload); err != nil {
		t.Fatalf("add body must be a JSON array: %v", err)
	}
	if len(payload) != 1 {
		t.Fatalf("add body carries %d sites, want one", len(payload))
	}
	if payload[0].Name != "peer" {
		t.Errorf("add body name = %q, want peer", payload[0].Name)
	}
}

func TestEditPeer(t *testing.T) {
	var gotPath, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotBody = readRequestBody(r)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	site := SiteReplicationPeerEdit{
		Name:          "peer",
		Endpoint:      "http://localhost:9003",
		SkipTLSVerify: true,
	}
	if err := c.EditPeer(context.Background(), site); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(gotPath, "/site-replication/edit") {
		t.Errorf("wrong path: %s", gotPath)
	}
	// site-replication/edit parses a single PeerInfo whose endpoint field is
	// "endpoint" (singular); the add-only "endpoints" field and the array body
	// are rejected by RustFS 1.0.3.
	// The body is never printed on failure: it carries the peer credentials.
	if strings.Contains(gotBody, `"endpoints"`) {
		t.Error("edit body must not use the add-only \"endpoints\" field")
	}
	if !strings.HasPrefix(gotBody, "{") {
		t.Error("edit body must be a single object, not the add-only array")
	}
	var payload SiteReplicationPeerEdit
	if err := json.Unmarshal([]byte(gotBody), &payload); err != nil {
		t.Fatalf("edit body must be a PeerInfo object: %v", err)
	}
	if payload.Name != "peer" || payload.Endpoint != "http://localhost:9003" {
		t.Errorf("edit body name/endpoint = %q/%q, want peer/http://localhost:9003", payload.Name, payload.Endpoint)
	}
	if !payload.SkipTLSVerify {
		t.Error("edit body must set skipTlsVerify")
	}
}

func TestRemovePeer(t *testing.T) {
	var gotPath, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A 1.0.x server does not serve the v2 capability route, so RemovePeer
		// falls back to the legacy remove route.
		if r.Method == http.MethodGet && r.URL.Path == siteReplicationRemoveV2CapabilitiesPath {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`))
			return
		}
		gotPath = r.URL.Path
		gotBody = readRequestBody(r)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	c := testSiteReplicationRemoveClient(server)

	if err := c.RemovePeer(context.Background(), []string{"peer"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(gotPath, "/site-replication/remove") {
		t.Errorf("wrong path: %s", gotPath)
	}
	var body struct {
		Sites []string `json:"sites"`
	}
	if err := json.Unmarshal([]byte(gotBody), &body); err != nil {
		t.Fatalf("invalid JSON body: %v", err)
	}
	if len(body.Sites) != 1 || body.Sites[0] != "peer" {
		t.Errorf("remove body carries %d sites, want one", len(body.Sites))
	}
}

func TestSiteReplicationInfo(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("expected GET, got %s", r.Method)
		}
		if !strings.Contains(r.URL.Path, "/site-replication/info") {
			t.Errorf("wrong path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"enabled":true,"name":"local","sites":[{"name":"peer","endpoint":"http://localhost:9002","deploymentID":"dep1"}]}`))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	info, err := c.SiteReplicationInfo(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !info.Enabled || len(info.Sites) != 1 || info.Sites[0].Name != "peer" || info.Sites[0].Endpoint != "http://localhost:9002" {
		t.Errorf("unexpected info: %+v", info)
	}
}

func TestSiteReplicationResyncOp(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path + "?" + r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"op":"start","id":"abc","status":"success","state":"pending"}`))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	resync, err := c.SiteReplicationResyncOp(context.Background(), "start", SiteReplicationPeer{Name: "peer", DeploymentID: "dep1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(gotPath, "/site-replication/resync/op") {
		t.Errorf("wrong path: %s", gotPath)
	}
	if !strings.Contains(gotPath, "operation=start") {
		t.Errorf("expected operation=start, got: %s", gotPath)
	}
	if resync.OpType != "start" || resync.Status != "success" {
		t.Errorf("unexpected resync: %+v", resync)
	}
}

// repairPreflightReply is the dry-run response shape: camelCase fields, a
// site map keyed by deployment ID, and the "replication" family.
const repairPreflightReply = `{"mode":"dry-run","status":"planned","preflightToken":"preflight-token",` +
	`"retryEvents":2,"sites":{"dep-peer":{"deploymentId":"dep-peer","name":"peer",` +
	`"families":{"replication":{"planned":1,"succeeded":0,"failed":0,"retryEvents":2,` +
	`"tasks":[{"taskId":"task-1","status":"planned"}],"errors":[]}}}}}`

func TestSiteReplicationRepairPreflight(t *testing.T) {
	var gotMethod, gotPath, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotBody = r.Method, r.URL.Path, readRequestBody(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(repairPreflightReply))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	preflight, err := c.SiteReplicationRepairPreflight(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotMethod != http.MethodPut || !strings.Contains(gotPath, "/site-replication/repair") {
		t.Errorf("preflight sent %s %s, want PUT /site-replication/repair", gotMethod, gotPath)
	}
	if gotBody != `{"mode":"dry-run"}` {
		t.Errorf("preflight body = %s, want a dry-run request", gotBody)
	}
	if preflight.PreflightToken != "preflight-token" || preflight.RetryEvents != 2 {
		t.Errorf("unexpected preflight: %+v", preflight)
	}
	family := preflight.Sites["dep-peer"].Families["replication"]
	if family.Planned != 1 || family.Succeeded != 0 || family.RetryEvents != 2 {
		t.Errorf("unexpected family progress: %+v", family)
	}
	if len(family.Tasks) != 1 || family.Tasks[0].TaskID != "task-1" || family.Tasks[0].Status != "planned" {
		t.Errorf("unexpected tasks: %+v", family.Tasks)
	}
}

func TestSiteReplicationRepairExecute(t *testing.T) {
	var gotPath, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotBody = r.URL.Path, readRequestBody(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"mode":"execute","operationId":"op-1","status":"partial",` +
			`"sites":{"dep-peer":{"deploymentId":"dep-peer","name":"peer","families":{"replication":` +
			`{"planned":2,"succeeded":1,"failed":1,"retryEvents":0,` +
			`"tasks":[{"taskId":"task-1","status":"succeeded"},{"taskId":"task-2","status":"failed","error":"denied"}],` +
			`"errors":["denied"]}}}},"createdAt":"2026-10-20T10:00:00Z","updatedAt":"2026-10-20T10:00:05Z",` +
			`"completedAt":"2026-10-20T10:00:05Z"}`))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	operation, err := c.SiteReplicationRepairExecute(context.Background(), "preflight-token", "op-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(gotPath, "/site-replication/repair") {
		t.Errorf("wrong path: %s", gotPath)
	}
	wantBody := `{"mode":"execute","preflightToken":"preflight-token","operationId":"op-1"}`
	if gotBody != wantBody {
		t.Errorf("execute body = %s, want %s", gotBody, wantBody)
	}
	if operation.OperationID != "op-1" || operation.Status != "partial" {
		t.Errorf("unexpected operation: %+v", operation)
	}
	if operation.CompletedAt != "2026-10-20T10:00:05Z" {
		t.Errorf("completedAt = %q, want the RFC 3339 timestamp", operation.CompletedAt)
	}
	family := operation.Sites["dep-peer"].Families["replication"]
	if family.Failed != 1 || len(family.Errors) != 1 || family.Errors[0] != "denied" {
		t.Errorf("unexpected family progress: %+v", family)
	}
	if len(family.Tasks) != 2 || family.Tasks[1].Error != "denied" {
		t.Errorf("unexpected tasks: %+v", family.Tasks)
	}
}

func TestSiteReplicationRepairStatus(t *testing.T) {
	var gotMethod, gotPath, gotQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotQuery = r.Method, r.URL.Path, r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"mode":"execute","operationId":"op-1","status":"success",` +
			`"sites":{"dep-peer":{"deploymentId":"dep-peer","name":"peer","families":{"replication":` +
			`{"planned":1,"succeeded":1,"failed":0,"retryEvents":0,"tasks":[],"errors":[]}}}}` +
			`,"createdAt":"2026-10-20T10:00:00Z"}`))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	operation, err := c.SiteReplicationRepairStatus(context.Background(), "op-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotMethod != http.MethodGet || !strings.Contains(gotPath, "/site-replication/repair/status") {
		t.Errorf("status sent %s %s, want GET /site-replication/repair/status", gotMethod, gotPath)
	}
	if gotQuery != "operation-id=op-1" {
		t.Errorf("status query = %q, want operation-id=op-1", gotQuery)
	}
	if operation.Status != "success" {
		t.Errorf("status = %q, want success", operation.Status)
	}
	if operation.CompletedAt != "" {
		t.Errorf("completedAt = %q, want empty for an absent field", operation.CompletedAt)
	}
}

func TestSiteReplicationRepairErrors(t *testing.T) {
	cases := []struct {
		name   string
		code   string
		body   string
		detail string
	}{
		{
			name:   "site replication is not configured",
			code:   "InvalidRequest",
			body:   "site replication is not configured",
			detail: "site replication is not configured",
		},
		{
			name:   "stale preflight",
			code:   "PreconditionFailed",
			body:   "site replication repair preflight is stale",
			detail: "preflight is stale",
		},
		{
			name:   "operation id bound to another preflight",
			code:   "ClientTokenConflict",
			body:   "repair operation ID is already bound to a different preflight",
			detail: "already bound to a different preflight",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Error><Code>` + tc.code +
					`</Code><Message>` + tc.body + `</Message></Error>`))
			}))
			defer server.Close()
			c := testSiteReplicationClient(server)

			_, err := c.SiteReplicationRepairExecute(context.Background(), "token", "op-1")
			if err == nil {
				t.Fatal("expected an error")
			}
			if !IsAPIErrorCode(err, tc.code) {
				t.Errorf("error code = %v, want %s", err, tc.code)
			}
			if !strings.Contains(err.Error(), tc.detail) {
				t.Errorf("error = %q, want detail %q", err.Error(), tc.detail)
			}
		})
	}
}

// TestSiteReplicationRepairRequestErrors covers the transport failures of the
// preflight and status calls, which the provider reports as read/create errors.
func TestSiteReplicationRepairRequestErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("repair is busy"))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	if _, err := c.SiteReplicationRepairPreflight(context.Background()); err == nil || !strings.Contains(err.Error(), "repair is busy") {
		t.Errorf("preflight error = %v, want the server message", err)
	}
	if _, err := c.SiteReplicationRepairStatus(context.Background(), "op-1"); err == nil || !strings.Contains(err.Error(), "repair is busy") {
		t.Errorf("status error = %v, want the server message", err)
	}
}

func testSiteReplicationClient(server *httptest.Server) RustfsAdmin {
	c := New(&RustfsAdminConfig{
		Endpoint:  server.Listener.Addr().String(),
		AccessKey: "admin",
	})
	c.accessSecret = "secret"
	return c
}

func testSiteReplicationRemoveClient(server *httptest.Server) RustfsAdmin {
	return New(&RustfsAdminConfig{
		Endpoint:         server.Listener.Addr().String(),
		AccessKey:        "admin",
		AccessSecret:     "secret",
		RetryMaxAttempts: 1,
	})
}

const (
	siteReplicationRemoveV2CapabilitiesPath = "/rustfs/admin/v3/site-replication/remove-v2/capabilities"
	siteReplicationRemoveV2Path             = "/rustfs/admin/v3/site-replication/remove-v2"
	siteReplicationLegacyRemovePath         = "/rustfs/admin/v3/site-replication/remove"
)

type siteRemoveRequest struct {
	method string
	path   string
	body   string
}

func recordSiteRemoveRequest(requests *[]siteRemoveRequest, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	*requests = append(*requests, siteRemoveRequest{
		method: r.Method,
		path:   r.URL.Path,
		body:   string(body),
	})
}

const (
	siteRemoveDryRunReply = `{"contractVersion":2,"operationId":"op-1","status":"planned",` +
		`"preflightToken":"tok-1","removedDeploymentIds":[],"decommissionedDeploymentIds":[],` +
		`"pendingPeers":[],"localCleanupComplete":false,"errors":[]}`
	siteRemoveSuccessReply = `{"contractVersion":2,"operationId":"op-1","status":"success",` +
		`"preflightToken":"tok-1","removedDeploymentIds":["dep-peer"],"decommissionedDeploymentIds":["dep-peer"],` +
		`"pendingPeers":[],"localCleanupComplete":true,"errors":[]}`
	siteRemoveCapabilitiesReply = `{"contractVersion":2,"durableCleanup":true}`
)

func TestRemovePeerV2FeatureSpecs(t *testing.T) {
	checks := []struct {
		feature Feature
		route   string
	}{
		{FeatureSiteReplicationRemoveV2, "PUT /rustfs/admin/v3/site-replication/remove-v2"},
		{FeatureSiteReplicationRemoveV2Capabilities, "GET /rustfs/admin/v3/site-replication/remove-v2/capabilities"},
	}
	for _, check := range checks {
		if got := check.feature.Route(); got != check.route {
			t.Errorf("%s route = %q, want %q", check.feature, got, check.route)
		}
		spec := featureSpecFor(check.feature)
		if spec.minVersion == nil || spec.minVersion.String() != "1.1.0" {
			t.Errorf("%s minVersion = %v, want 1.1.0", check.feature, spec.minVersion)
		}
		if spec.version != "" {
			t.Errorf("%s version = %q, want the v3 default", check.feature, spec.version)
		}
	}
}

func TestRemovePeerV2Success(t *testing.T) {
	var requests []siteRemoveRequest
	names := []string{"peer"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordSiteRemoveRequest(&requests, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == siteReplicationRemoveV2CapabilitiesPath:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, siteRemoveCapabilitiesReply)
		case r.Method == http.MethodPut && r.URL.Path == siteReplicationRemoveV2Path:
			body := requests[len(requests)-1].body
			if strings.Contains(body, `"mode":"dry-run"`) {
				// Mutate the caller's slice after the dry-run to prove the
				// provider kept one immutable copy for the execute phase.
				names[0] = "mutated"
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, siteRemoveDryRunReply)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, siteRemoveSuccessReply)
		default:
			t.Errorf("unexpected request in v2 success flow: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := testSiteReplicationRemoveClient(server)
	if err := client.RemovePeer(context.Background(), names); err != nil {
		t.Fatalf("RemovePeer: %v", err)
	}

	if len(requests) != 3 {
		t.Fatalf("requests = %d (%+v), want capabilities + dry-run + execute", len(requests), requests)
	}
	if requests[0].method != http.MethodGet || requests[0].path != siteReplicationRemoveV2CapabilitiesPath {
		t.Errorf("first request = %s %s, want capabilities GET", requests[0].method, requests[0].path)
	}

	var dryRun SiteReplicationRemoveV2Request
	if err := json.Unmarshal([]byte(requests[1].body), &dryRun); err != nil {
		t.Fatalf("dry-run body is not JSON: %v", err)
	}
	if requests[1].method != http.MethodPut || requests[1].path != siteReplicationRemoveV2Path {
		t.Errorf("dry-run request = %s %s", requests[1].method, requests[1].path)
	}
	if dryRun.Mode != SiteReplicationRemoveV2DryRun {
		t.Errorf("dry-run mode = %q, want dry-run", dryRun.Mode)
	}
	if len(dryRun.Sites) != 1 || dryRun.Sites[0] != "peer" {
		t.Errorf("dry-run sites = %v, want [peer]", dryRun.Sites)
	}
	if dryRun.OperationID != "" || dryRun.PreflightToken != "" {
		t.Errorf("dry-run unexpectedly carried operationId/preflightToken: %+v", dryRun)
	}

	var execute SiteReplicationRemoveV2Request
	if err := json.Unmarshal([]byte(requests[2].body), &execute); err != nil {
		t.Fatalf("execute body is not JSON: %v", err)
	}
	if execute.Mode != SiteReplicationRemoveV2Execute || execute.OperationID != "op-1" || execute.PreflightToken != "tok-1" {
		t.Errorf("execute request = %+v, want mode=execute operationId=op-1 preflightToken=tok-1", execute)
	}
	if len(execute.Sites) != 1 || execute.Sites[0] != "peer" {
		t.Errorf("execute sites = %v, want the immutable [peer] snapshot", execute.Sites)
	}
}

func TestRemovePeerV2DryRunFailureDoesNotExecuteOrFallBack(t *testing.T) {
	var requests []siteRemoveRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordSiteRemoveRequest(&requests, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == siteReplicationRemoveV2CapabilitiesPath:
			_, _ = io.WriteString(w, siteRemoveCapabilitiesReply)
		case r.Method == http.MethodPut && r.URL.Path == siteReplicationRemoveV2Path:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `<Error><Code>InvalidRequest</Code><Message>dry-run exploded</Message></Error>`)
		default:
			t.Errorf("unexpected request after dry-run failure: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	client := testSiteReplicationRemoveClient(server)
	err := client.RemovePeer(context.Background(), []string{"peer"})
	if err == nil || !strings.Contains(err.Error(), "dry-run exploded") {
		t.Fatalf("RemovePeer error = %v, want the dry-run failure", err)
	}
	if !IsAPIErrorCode(err, "InvalidRequest") {
		t.Errorf("error lost its APIError code: %v", err)
	}
	if len(requests) != 2 {
		t.Errorf("requests = %d (%+v), want capabilities + dry-run only", len(requests), requests)
	}
}

func TestRemovePeerV2DryRunErrorStatusDoesNotExecute(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantDetail string
	}{
		{
			name: "failed status and errors",
			body: `{"contractVersion":2,"operationId":"op-1","status":"failed","preflightToken":"tok-1",` +
				`"errors":["plan rejected"]}`,
			wantDetail: "plan rejected",
		},
		{
			name: "planned status with errors",
			body: `{"contractVersion":2,"operationId":"op-1","status":"planned","preflightToken":"tok-1",` +
				`"errors":["dry-run warning failed"]}`,
			wantDetail: "dry-run warning failed",
		},
		{
			name:       "error status without errors",
			body:       `{"contractVersion":2,"operationId":"op-1","status":"error","preflightToken":"tok-1"}`,
			wantDetail: `status "error"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests []siteRemoveRequest
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordSiteRemoveRequest(&requests, r)
				switch {
				case r.Method == http.MethodGet && r.URL.Path == siteReplicationRemoveV2CapabilitiesPath:
					_, _ = io.WriteString(w, siteRemoveCapabilitiesReply)
				case r.Method == http.MethodPut && r.URL.Path == siteReplicationRemoveV2Path:
					if strings.Contains(requests[len(requests)-1].body, `"mode":"execute"`) {
						t.Error("execute was sent after a failed dry-run")
					}
					_, _ = io.WriteString(w, tc.body)
				default:
					t.Errorf("unexpected request after failed dry-run: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusInternalServerError)
				}
			}))
			defer server.Close()

			client := testSiteReplicationRemoveClient(server)
			err := client.RemovePeer(context.Background(), []string{"peer"})
			if err == nil || !strings.Contains(err.Error(), tc.wantDetail) {
				t.Fatalf("RemovePeer error = %v, want detail %q", err, tc.wantDetail)
			}
			if len(requests) != 2 {
				t.Errorf("requests = %d (%+v), want capabilities + dry-run only", len(requests), requests)
			}
		})
	}
}

func TestRemovePeerV2DryRunMalformedDoesNotExecute(t *testing.T) {
	var requests []siteRemoveRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordSiteRemoveRequest(&requests, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == siteReplicationRemoveV2CapabilitiesPath:
			_, _ = io.WriteString(w, siteRemoveCapabilitiesReply)
		case r.Method == http.MethodPut && r.URL.Path == siteReplicationRemoveV2Path:
			_, _ = io.WriteString(w, `{"contractVersion":2,"status":"planned"}`)
		default:
			t.Errorf("unexpected request after malformed dry-run: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	client := testSiteReplicationRemoveClient(server)
	err := client.RemovePeer(context.Background(), []string{"peer"})
	if err == nil || !strings.Contains(err.Error(), "did not return an operationId and preflightToken") {
		t.Fatalf("RemovePeer error = %v, want a missing-token diagnostic", err)
	}
	if len(requests) != 2 {
		t.Errorf("requests = %d (%+v), want capabilities + dry-run only", len(requests), requests)
	}
}

func TestRemovePeerV2ExecuteFailureDoesNotFallBack(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		wantDetail string
	}{
		{
			name:       "HTTP failure",
			status:     http.StatusInternalServerError,
			body:       `<Error><Code>InternalError</Code><Message>execute exploded</Message></Error>`,
			wantDetail: "execute exploded",
		},
		{
			name:   "partial status",
			status: http.StatusOK,
			body: `{"contractVersion":2,"operationId":"op-1","status":"Partial","preflightToken":"tok-1",` +
				`"removedDeploymentIds":["dep-peer"],"decommissionedDeploymentIds":["dep-peer"],` +
				`"pendingPeers":["dep-peer"],"localCleanupComplete":true,"errors":["peer b failed"]}`,
			wantDetail: "peer b failed",
		},
		{
			name:       "failed without detail",
			status:     http.StatusOK,
			body:       `{"contractVersion":2,"operationId":"op-1","status":"failed","preflightToken":"tok-1"}`,
			wantDetail: "no error detail",
		},
		{
			name:       "malformed execute response",
			status:     http.StatusOK,
			body:       `{not-json`,
			wantDetail: "decode site replication remove-v2 response",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests []siteRemoveRequest
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordSiteRemoveRequest(&requests, r)
				switch {
				case r.Method == http.MethodGet && r.URL.Path == siteReplicationRemoveV2CapabilitiesPath:
					_, _ = io.WriteString(w, siteRemoveCapabilitiesReply)
				case r.Method == http.MethodPut && r.URL.Path == siteReplicationRemoveV2Path:
					if strings.Contains(requests[len(requests)-1].body, `"mode":"dry-run"`) {
						_, _ = io.WriteString(w, siteRemoveDryRunReply)
						return
					}
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				default:
					t.Errorf("unexpected request after execute failure: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusInternalServerError)
				}
			}))
			defer server.Close()

			client := testSiteReplicationRemoveClient(server)
			err := client.RemovePeer(context.Background(), []string{"peer"})
			if err == nil || !strings.Contains(err.Error(), tc.wantDetail) {
				t.Fatalf("RemovePeer error = %v, want detail %q", err, tc.wantDetail)
			}
			if len(requests) != 3 {
				t.Errorf("requests = %d (%+v), want capabilities + dry-run + execute", len(requests), requests)
			}
			for _, req := range requests {
				if req.path == siteReplicationLegacyRemovePath {
					t.Error("execute failure fell back to the legacy remove route")
				}
			}
		})
	}
}

func TestRemovePeerFallsBackToLegacyOnUnsupportedCapabilities(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{name: "old contract", status: http.StatusOK, body: `{"contractVersion":1,"durableCleanup":true}`},
		{name: "durable cleanup false", status: http.StatusOK, body: `{"contractVersion":2,"durableCleanup":false}`},
		{name: "missing fields", status: http.StatusOK, body: `{}`},
		{name: "not found", status: http.StatusNotFound, body: `<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`},
		{name: "method not allowed", status: http.StatusMethodNotAllowed, body: `<Error><Code>MethodNotAllowed</Code><Message>not allowed</Message></Error>`},
		{name: "not implemented status", status: http.StatusNotImplemented, body: `<Error><Code>NotImplemented</Code><Message>not implemented</Message></Error>`},
		{name: "upgrade required", status: http.StatusUpgradeRequired, body: ``},
		{name: "not implemented code", status: http.StatusBadRequest, body: `<Error><Code>NotImplemented</Code><Message>not implemented</Message></Error>`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests []siteRemoveRequest
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordSiteRemoveRequest(&requests, r)
				switch {
				case r.Method == http.MethodGet && r.URL.Path == siteReplicationRemoveV2CapabilitiesPath:
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				case r.Method == http.MethodPut && r.URL.Path == siteReplicationLegacyRemovePath:
					w.WriteHeader(http.StatusOK)
				default:
					t.Errorf("unexpected request in legacy fallback: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			client := testSiteReplicationRemoveClient(server)
			if err := client.RemovePeer(context.Background(), []string{"peer"}); err != nil {
				t.Fatalf("RemovePeer: %v", err)
			}
			if len(requests) != 2 {
				t.Fatalf("requests = %d (%+v), want capabilities + legacy remove", len(requests), requests)
			}
			if requests[1].method != http.MethodPut || requests[1].path != siteReplicationLegacyRemovePath {
				t.Errorf("fallback request = %s %s, want legacy PUT", requests[1].method, requests[1].path)
			}
			if requests[1].body != `{"sites":["peer"]}` {
				t.Errorf("legacy remove body = %s, want the unchanged sites payload", requests[1].body)
			}
		})
	}
}

func TestRemovePeerMalformedCapabilitiesIsAnError(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{name: "invalid JSON", body: `{`},
		{name: "wrong contract type", body: `{"contractVersion":"two","durableCleanup":true}`},
		{name: "empty body", body: ``},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests []siteRemoveRequest
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordSiteRemoveRequest(&requests, r)
				if r.Method == http.MethodGet && r.URL.Path == siteReplicationRemoveV2CapabilitiesPath {
					w.WriteHeader(http.StatusOK)
					_, _ = io.WriteString(w, tc.body)
					return
				}
				t.Errorf("unexpected request after malformed capabilities: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()

			client := testSiteReplicationRemoveClient(server)
			err := client.RemovePeer(context.Background(), []string{"peer"})
			if err == nil || !strings.Contains(err.Error(), "decode site replication remove-v2 capabilities") {
				t.Fatalf("RemovePeer error = %v, want a decode error", err)
			}
			if len(requests) != 1 {
				t.Errorf("requests = %d (%+v), want only the capability probe", len(requests), requests)
			}
		})
	}
}

func TestRemovePeerUnexpectedCapabilityProbeErrorsSurface(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{name: "unauthorized", status: http.StatusUnauthorized, body: `<Error><Code>AccessDenied</Code><Message>auth required</Message></Error>`},
		{name: "forbidden", status: http.StatusForbidden, body: `<Error><Code>AccessDenied</Code><Message>denied</Message></Error>`},
		{name: "server error", status: http.StatusInternalServerError, body: `<Error><Code>InternalError</Code><Message>probe exploded</Message></Error>`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests []siteRemoveRequest
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordSiteRemoveRequest(&requests, r)
				if r.Method == http.MethodGet && r.URL.Path == siteReplicationRemoveV2CapabilitiesPath {
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
					return
				}
				t.Errorf("probe error silently fell back: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()

			client := testSiteReplicationRemoveClient(server)
			err := client.RemovePeer(context.Background(), []string{"peer"})
			if err == nil {
				t.Fatal("expected the capability probe error to surface")
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tc.status {
				t.Errorf("error = %v, want API status %d", err, tc.status)
			}
			if len(requests) != 1 {
				t.Errorf("requests = %d (%+v), want only the failed probe", len(requests), requests)
			}
		})
	}

	t.Run("transport error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		endpoint := server.Listener.Addr().String()
		server.Close()

		client := New(&RustfsAdminConfig{
			Endpoint:         endpoint,
			AccessKey:        "admin",
			AccessSecret:     "secret",
			RetryMaxAttempts: 1,
		})
		err := client.RemovePeer(context.Background(), []string{"peer"})
		if err == nil {
			t.Fatal("expected the transport error to surface")
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			t.Errorf("transport error must not become an APIError: %v", err)
		}
	})
}

func TestRemovePeerDoesNotPersistNegativeCapabilities(t *testing.T) {
	var (
		mu              sync.Mutex
		capabilityCalls int
		legacyCalls     int
		v2Calls         int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == siteReplicationRemoveV2CapabilitiesPath:
			capabilityCalls++
			call := capabilityCalls
			mu.Unlock()
			if call == 1 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`)
				return
			}
			_, _ = io.WriteString(w, siteRemoveCapabilitiesReply)
		case r.Method == http.MethodPut && r.URL.Path == siteReplicationLegacyRemovePath:
			legacyCalls++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && r.URL.Path == siteReplicationRemoveV2Path:
			v2Calls++
			mu.Unlock()
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), `"mode":"dry-run"`) {
				_, _ = io.WriteString(w, siteRemoveDryRunReply)
				return
			}
			_, _ = io.WriteString(w, siteRemoveSuccessReply)
		default:
			mu.Unlock()
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	client := testSiteReplicationRemoveClient(server)
	if err := client.RemovePeer(context.Background(), []string{"peer"}); err != nil {
		t.Fatalf("first RemovePeer: %v", err)
	}
	if err := client.RemovePeer(context.Background(), []string{"peer"}); err != nil {
		t.Fatalf("second RemovePeer: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if capabilityCalls != 2 {
		t.Errorf("capability probes = %d, want 2 (negative result not cached)", capabilityCalls)
	}
	if legacyCalls != 1 {
		t.Errorf("legacy calls = %d, want 1", legacyCalls)
	}
	if v2Calls != 2 {
		t.Errorf("remove-v2 calls = %d, want dry-run + execute on the second call", v2Calls)
	}
}

func readRequestBody(r *http.Request) string {
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

// siteReplicationStatusReply mirrors the wire shape of
// site-replication/status: sites keyed by deployment ID (PeerInfo values),
// PascalCase summary counters, peer errors and the retry queue.
const siteReplicationStatusReply = `{"enabled":true,"MaxBuckets":7,"MaxUsers":3,"MaxGroups":2,` +
	`"MaxPolicies":4,"MaxILMExpiryRules":1,` +
	`"Sites":{"dep-a":{"name":"alpha","endpoint":"http://alpha:9000","deploymentID":"dep-a",` +
	`"sync":"enable","skipTlsVerify":true,"replicate-ilm-expiry":true},` +
	`"dep-b":{"name":"beta","endpoint":"http://beta:9000","deploymentID":"dep-b",` +
	`"sync":"disable","skipTlsVerify":false,"replicate-ilm-expiry":false}},` +
	`"StatsSummary":{"dep-a":{"ReplicatedBuckets":7,"ReplicatedTags":2,"TotalBucketsCount":9,` +
	`"TotalCorsConfigCount":1,"apiVersion":"1"},"dep-b":{"ReplicatedBuckets":0}},` +
	`"PeerErrors":{"dep-b":{"name":"beta","endpoint":"http://beta:9000","error":"connection refused"}},` +
	`"RetryStats":{"pending":2,"failed":1,"lastError":"dial tcp: refused"},"apiVersion":"1"}`

func TestSiteReplicationStatus(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(siteReplicationStatusReply))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	status, err := c.SiteReplicationStatus(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasSuffix(gotPath, "/site-replication/status") {
		t.Errorf("wrong path: %s", gotPath)
	}
	if !status.Enabled {
		t.Error("enabled = false, want true")
	}
	if status.MaxBuckets != 7 || status.MaxUsers != 3 || status.MaxGroups != 2 ||
		status.MaxPolicies != 4 || status.MaxILMExpiryRules != 1 {
		t.Errorf("max counters = %+v", status)
	}
	if status.APIVersion != "1" {
		t.Errorf("api version = %q, want 1", status.APIVersion)
	}

	alpha, ok := status.Sites["dep-a"]
	if !ok {
		t.Fatalf("sites missing dep-a: %+v", status.Sites)
	}
	if alpha.Name != "alpha" || alpha.Endpoint != "http://alpha:9000" ||
		alpha.SyncState != "enable" || !alpha.SkipTLSVerify || !alpha.ReplicateILMExpiry {
		t.Errorf("alpha = %+v", alpha)
	}
	beta, ok := status.Sites["dep-b"]
	if !ok || beta.SyncState != "disable" {
		t.Errorf("beta = %+v, want sync disable", beta)
	}

	summary, ok := status.StatsSummary["dep-a"]
	if !ok {
		t.Fatalf("stats summary missing dep-a: %+v", status.StatsSummary)
	}
	if summary.ReplicatedBuckets != 7 || summary.ReplicatedTags != 2 ||
		summary.TotalBucketsCount != 9 || summary.TotalCorsConfigCount != 1 {
		t.Errorf("dep-a summary = %+v", summary)
	}

	peerErr, ok := status.PeerErrors["dep-b"]
	if !ok {
		t.Fatalf("peer errors missing dep-b: %+v", status.PeerErrors)
	}
	if peerErr.Name != "beta" || peerErr.Error != "connection refused" {
		t.Errorf("peer error = %+v", peerErr)
	}

	if status.RetryStats == nil {
		t.Fatal("retry stats missing")
	}
	if status.RetryStats.Pending != 2 || status.RetryStats.Failed != 1 ||
		status.RetryStats.LastError != "dial tcp: refused" {
		t.Errorf("retry stats = %+v", status.RetryStats)
	}
}

func TestSiteReplicationStatusUnsupported(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write([]byte("not implemented"))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	_, err := c.SiteReplicationStatus(context.Background())
	if err == nil {
		t.Fatal("expected an error")
	}
	if !IsUnsupportedFeature(err) {
		t.Fatalf("error = %v, want an unsupported-feature error", err)
	}
	if !strings.Contains(err.Error(), "site-replication/status") {
		t.Errorf("error does not name the route: %v", err)
	}
}

func TestSiteReplicationStatusDecodeError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{not-json`))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	_, err := c.SiteReplicationStatus(context.Background())
	if err == nil || !strings.Contains(err.Error(), "decode site replication status") {
		t.Fatalf("error = %v, want a decode error", err)
	}
}

// siteReplicationMetaInfoReply carries the full SRInfo document with one
// bucket, one policy, two users, one group, one mapping of each kind and one
// ILM expiry rule.
const siteReplicationMetaInfoReply = `{"enabled":true,"name":"alpha","deploymentID":"dep-a",` +
	`"apiVersion":"1","buckets":{"photos":{}},"policies":{"readonly":{}},` +
	`"userPolicies":{"alice":{"policy":"readonly"}},"userInfoMap":{"alice":{},"bob":{}},` +
	`"groupDescMap":{"auditors":{}},"groupPolicies":{"auditors":{"policy":"readonly"}},` +
	`"replicationCfg":{"photos":{"role":"arn"}},` +
	`"ilmExpiryRules":{"rule-1":{"bucket":"photos"}},` +
	`"state":{"name":"alpha","peers":{"dep-a":{},"dep-b":{}},"updatedAt":"2026-01-02T03:04:05Z"}}`

func TestSiteReplicationMetaInfo(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(siteReplicationMetaInfoReply))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	info, err := c.SiteReplicationMetaInfo(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasSuffix(gotPath, "/site-replication/metainfo") {
		t.Errorf("wrong path: %s", gotPath)
	}

	want := SiteReplicationMetaInfo{
		Enabled:                true,
		Name:                   "alpha",
		DeploymentID:           "dep-a",
		APIVersion:             "1",
		StateName:              "alpha",
		StateUpdatedAt:         "2026-01-02T03:04:05Z",
		PeerCount:              2,
		BucketCount:            1,
		PolicyCount:            1,
		UserCount:              2,
		GroupCount:             1,
		UserPolicyCount:        1,
		GroupPolicyCount:       1,
		ILMExpiryRuleCount:     1,
		ReplicationConfigCount: 1,
	}
	if info != want {
		t.Errorf("metainfo = %+v, want %+v", info, want)
	}
}

func TestSiteReplicationMetaInfoArrayILMExpiryRules(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"enabled":true,"ilmExpiryRules":[{"bucket":"a"},{"bucket":"b"}]}`))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	info, err := c.SiteReplicationMetaInfo(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if info.ILMExpiryRuleCount != 2 {
		t.Errorf("ilm expiry rule count = %d, want 2 (array form)", info.ILMExpiryRuleCount)
	}
}

func TestSiteReplicationMetaInfoError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("access denied"))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	_, err := c.SiteReplicationMetaInfo(context.Background())
	if err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("error = %v, want the server message", err)
	}
}

func TestSiteReplicationMetaInfoDecodeError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{not-json`))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	_, err := c.SiteReplicationMetaInfo(context.Background())
	if err == nil || !strings.Contains(err.Error(), "decode site replication metainfo") {
		t.Fatalf("error = %v, want a decode error", err)
	}
}

func TestSiteReplicationResyncOpError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("invalid deployment id"))
	}))
	defer server.Close()
	c := testSiteReplicationClient(server)

	_, err := c.SiteReplicationResyncOp(context.Background(), "start", SiteReplicationPeer{DeploymentID: "dep-a"})
	if err == nil || !strings.Contains(err.Error(), "invalid deployment id") {
		t.Fatalf("error = %v, want the server message", err)
	}
}

func TestJSONCollectionLen(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
	}{
		{name: "empty", raw: "", want: 0},
		{name: "object", raw: `{"a":{},"b":{}}`, want: 2},
		{name: "array", raw: `[{},{}]`, want: 2},
		{name: "neither", raw: `"scalar"`, want: 0},
		{name: "invalid", raw: `{`, want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := jsonCollectionLen(json.RawMessage(tc.raw)); got != tc.want {
				t.Errorf("jsonCollectionLen(%q) = %d, want %d", tc.raw, got, tc.want)
			}
		})
	}
}
