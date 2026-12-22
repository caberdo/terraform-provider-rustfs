// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

// featureRecordedRequest is one request seen by a featureRouteServer.
type featureRecordedRequest struct {
	Method string
	Path   string
	Query  string
	Body   string
	Header http.Header
}

// featureRouteServer answers healthinfo with a fixed RustFS version and
// forwards every other request to route, recording each request in order.
type featureRouteServer struct {
	mu       sync.Mutex
	requests []featureRecordedRequest
	client   *rustfs.RustfsAdmin
}

func newFeatureRouteServer(t *testing.T, version string, route http.HandlerFunc) *featureRouteServer {
	t.Helper()

	server := &featureRouteServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		server.mu.Lock()
		server.requests = append(server.requests, featureRecordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Body:   string(body),
			Header: r.Header.Clone(),
		})
		server.mu.Unlock()

		if r.Method == http.MethodGet && r.URL.Path == "/rustfs/admin/v3/healthinfo" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"version":"refs/tags/`+version+`"}`)
			return
		}
		route(w, r)
	}))
	t.Cleanup(srv.Close)

	client := rustfs.New(&rustfs.RustfsAdminConfig{
		AccessKey:        "unit-test-access-key",
		AccessSecret:     "unit-test-secret-key",
		Endpoint:         strings.TrimPrefix(srv.URL, "http://"),
		RetryMaxAttempts: 1,
	})
	server.client = &client
	return server
}

func (s *featureRouteServer) calls() []featureRecordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]featureRecordedRequest(nil), s.requests...)
}

func (s *featureRouteServer) callsTo(method, path string) []featureRecordedRequest {
	var out []featureRecordedRequest
	for _, req := range s.calls() {
		if req.Method == method && req.Path == path {
			out = append(out, req)
		}
	}
	return out
}
