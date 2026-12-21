// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

type vectorRecordedRequest struct {
	Method        string
	Path          string
	EscapedPath   string
	RequestURI    string
	RawQuery      string
	Body          string
	Authorization string
	ContentType   string
	Accept        string
}

// vectorTestServer serves the RustFS healthinfo version route itself and
// delegates every other request to handler, recording each request so tests
// can pin methods, paths, encoding, queries, bodies and signing scope.
type vectorTestServer struct {
	t            *testing.T
	srv          *httptest.Server
	client       *rustfs.RustfsAdmin
	version      string
	healthStatus int
	mu           sync.Mutex
	requests     []vectorRecordedRequest
}

func newVectorTestServer(t *testing.T, handler http.HandlerFunc) *vectorTestServer {
	t.Helper()
	env := &vectorTestServer{t: t, version: "refs/tags/1.1.0"}
	env.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		env.mu.Lock()
		env.requests = append(env.requests, vectorRecordedRequest{
			Method:        r.Method,
			Path:          r.URL.Path,
			EscapedPath:   r.URL.EscapedPath(),
			RequestURI:    r.RequestURI,
			RawQuery:      r.URL.RawQuery,
			Body:          string(body),
			Authorization: r.Header.Get("Authorization"),
			ContentType:   r.Header.Get("Content-Type"),
			Accept:        r.Header.Get("Accept"),
		})
		env.mu.Unlock()

		if r.URL.Path == "/rustfs/admin/v3/healthinfo" {
			if env.healthStatus != 0 {
				w.WriteHeader(env.healthStatus)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"version":"`+env.version+`"}`)
			return
		}
		if handler == nil {
			http.Error(w, "unrouted request "+r.Method+" "+r.URL.Path, http.StatusInternalServerError)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(env.srv.Close)

	client := rustfs.New(&rustfs.RustfsAdminConfig{
		AccessKey:        "unit-test-access-key",
		AccessSecret:     "unit-test-secret-key",
		Endpoint:         endpointOf(env.srv),
		RetryMaxAttempts: 1,
	})
	env.client = &client
	return env
}

func (s *vectorTestServer) admin() *rustfs.RustfsAdmin {
	return s.client
}

func (s *vectorTestServer) service() rustfs.ServiceClient {
	return s.client.ForService(rustfs.ServiceS3Vectors)
}

func (s *vectorTestServer) serviceInRegion(region string) rustfs.ServiceClient {
	return s.client.ForService(rustfs.ServiceS3Vectors, rustfs.WithSigningRegion(region))
}

func (s *vectorTestServer) recorded() []vectorRecordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]vectorRecordedRequest(nil), s.requests...)
}

func (s *vectorTestServer) operationRequests() []vectorRecordedRequest {
	var operation []vectorRecordedRequest
	for _, request := range s.recorded() {
		if request.Path == "/rustfs/admin/v3/healthinfo" {
			continue
		}
		operation = append(operation, request)
	}
	return operation
}

func (s *vectorTestServer) onlyOperationRequest(t *testing.T) vectorRecordedRequest {
	t.Helper()
	requests := s.operationRequests()
	if len(requests) != 1 {
		t.Fatalf("expected exactly 1 operation request, got %d: %+v", len(requests), requests)
	}
	return requests[0]
}

func (s *vectorTestServer) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = nil
}

func vectorJSONError(code, message string, fields ...map[string]string) string {
	body := map[string]any{"__type": code, "message": message}
	if len(fields) > 0 {
		body["fieldList"] = fields
	}
	encoded, _ := json.Marshal(body)
	return string(encoded)
}

func decodeVectorBody(t *testing.T, body string) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("request body %q is not a JSON object: %v", body, err)
	}
	return decoded
}

func writeVectorJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}
