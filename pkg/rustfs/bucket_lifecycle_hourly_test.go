// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
)

const hourlyLifecycleResponse = `{"version":1,"revision":"11111111-1111-4111-8111-111111111111","rules":[{"id":"cache","status":"Enabled","hours":6,"filter":{"prefix":"cache/"}}]}`

func TestBucketLifecycleHourlyClientGet(t *testing.T) {
	var gotPath string
	client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.Method != http.MethodGet {
			t.Errorf("method = %s", r.Method)
		}
		w.Header().Set("ETag", `"11111111-1111-4111-8111-111111111111"`)
		v110WriteJSON(w, http.StatusOK, hourlyLifecycleResponse)
	})
	got, err := client.GetBucketLifecycleHourly(context.Background(), "bfx")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if want := "/rustfs/admin/v4/buckets/bfx/lifecycle/hourly"; gotPath != want {
		t.Errorf("path = %q, want %q", gotPath, want)
	}
	if got.Revision != "11111111-1111-4111-8111-111111111111" {
		t.Errorf("revision = %q", got.Revision)
	}
	if got.Document != `{"version":1,"rules":[{"id":"cache","status":"Enabled","hours":6,"filter":{"prefix":"cache/"}}]}` {
		t.Errorf("document = %q", got.Document)
	}
	if got.RawJSON != hourlyLifecycleResponse {
		t.Error("raw json not preserved")
	}
}

func TestBucketLifecycleHourlyClientPut(t *testing.T) {
	document := `{"version":1,"rules":[{"id":"cache","status":"Enabled","hours":6,"filter":{"prefix":"cache/"}}]}`
	sum := sha256.Sum256([]byte(document))
	wantHash := hex.EncodeToString(sum[:])

	var gotMethod, gotPath, gotIfMatch, gotHash, gotContentType string
	client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		gotIfMatch = r.Header.Get("If-Match")
		gotHash = r.Header.Get("X-Amz-Content-Sha256")
		gotContentType = r.Header.Get("Content-Type")
		w.Header().Set("ETag", `"22222222-2222-4222-8222-222222222222"`)
		v110WriteJSON(w, http.StatusOK, `{"version":1,"revision":"22222222-2222-4222-8222-222222222222","rules":[{"id":"cache","status":"Enabled","hours":6,"filter":{"prefix":"cache/"}}]}`)
	})
	got, err := client.PutBucketLifecycleHourly(context.Background(), "bfx", "11111111-1111-4111-8111-111111111111", document)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if gotMethod != http.MethodPut || gotPath != "/rustfs/admin/v4/buckets/bfx/lifecycle/hourly" {
		t.Errorf("request = %s %s", gotMethod, gotPath)
	}
	if gotIfMatch != `"11111111-1111-4111-8111-111111111111"` {
		t.Errorf("If-Match = %q", gotIfMatch)
	}
	if gotHash != wantHash {
		t.Errorf("x-amz-content-sha256 = %q, want %q", gotHash, wantHash)
	}
	if gotContentType != "application/json" {
		t.Errorf("Content-Type = %q", gotContentType)
	}
	if got.Revision != "22222222-2222-4222-8222-222222222222" {
		t.Errorf("revision = %q", got.Revision)
	}
}

func TestBucketLifecycleHourlyClientConflictsAndErrors(t *testing.T) {
	doc := `{"version":1,"rules":[]}`
	t.Run("412 is preserved as structured APIError", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusPreconditionFailed, "PreconditionFailed", "stale revision")
		})
		_, err := client.PutBucketLifecycleHourly(context.Background(), "b", "old", doc)
		if err == nil || IsUnsupportedFeature(err) || !IsAPIErrorCode(err, "PreconditionFailed") {
			t.Fatalf("expected PreconditionFailed APIError, got %v", err)
		}
	})

	t.Run("409 HourlyLifecycleUnavailable is preserved", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusConflict, "HourlyLifecycleUnavailable", "peer lacks support")
		})
		_, err := client.PutBucketLifecycleHourly(context.Background(), "b", "rev", doc)
		if err == nil || IsUnsupportedFeature(err) || !IsAPIErrorCode(err, "HourlyLifecycleUnavailable") {
			t.Fatalf("expected HourlyLifecycleUnavailable, got %v", err)
		}
	})

	t.Run("Missing bucket is preserved", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusNotFound, "NoSuchBucket", "gone")
		})
		_, err := client.GetBucketLifecycleHourly(context.Background(), "b")
		if !IsAPIErrorCode(err, "NoSuchBucket") || IsUnsupportedFeature(err) {
			t.Fatalf("expected NoSuchBucket, got %v", err)
		}
	})

	t.Run("501 becomes unsupported feature", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusNotImplemented, "NotImplemented", "no")
		})
		_, err := client.GetBucketLifecycleHourly(context.Background(), "b")
		v110AssertUnsupportedRoute(t, err, "GET/PUT /rustfs/admin/v4/buckets/{bucket}/lifecycle/hourly")
	})

	t.Run("511 becomes unsupported feature naming v4", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUpgradeRequired)
		})
		_, err := client.GetBucketLifecycleHourly(context.Background(), "b")
		var unsupported *UnsupportedFeatureError
		if !asUnsupported(err, &unsupported) || !unsupported.UpgradeRequired || unsupported.APIVersion != "v4" {
			t.Fatalf("expected v4 UpgradeRequired error, got %v", err)
		}
	})

	t.Run("invalid bucket argument is rejected by get and put", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.1.0", nil)
		if _, err := client.GetBucketLifecycleHourly(context.Background(), " "); err == nil {
			t.Error("expected get argument error")
		}
		if _, err := client.PutBucketLifecycleHourly(context.Background(), "", "rev", doc); err == nil {
			t.Error("expected put argument error")
		}
		if routed.Load() != 0 {
			t.Errorf("route called for invalid bucket")
		}
	})

	t.Run("response missing rules is a decode error", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteJSON(w, http.StatusOK, `{"version":1,"revision":"r"}`)
		})
		if _, err := client.GetBucketLifecycleHourly(context.Background(), "b"); err == nil {
			t.Fatal("expected decode/normalize error")
		}
	})

	t.Run("put invalid server response is a decode error", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				v110WriteJSON(w, http.StatusOK, `{"version":1}`)
				return
			}
			t.Errorf("unexpected %s", r.Method)
		})
		if _, err := client.PutBucketLifecycleHourly(context.Background(), "b", "rev", doc); err == nil {
			t.Fatal("expected decode error")
		}
	})

	t.Run("empty put response whose read-back has no revision errors", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				w.WriteHeader(http.StatusOK)
				return
			}
			v110WriteJSON(w, http.StatusOK, `{"version":1,"rules":[]}`)
		})
		if _, err := client.PutBucketLifecycleHourly(context.Background(), "b", "rev", doc); err == nil || !strings.Contains(err.Error(), "no revision") {
			t.Fatalf("expected no-revision error, got %v", err)
		}
	})

	t.Run("non-empty put response without revision and read-back without revision errors", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteJSON(w, http.StatusOK, `{"version":1,"rules":[]}`)
		})
		if _, err := client.PutBucketLifecycleHourly(context.Background(), "b", "rev", doc); err == nil || !strings.Contains(err.Error(), "reported none") {
			t.Fatalf("expected no-revision error, got %v", err)
		}
	})

	t.Run("old server is rejected before route", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.0.7", nil)
		_, err := client.GetBucketLifecycleHourly(context.Background(), "b")
		var unsupported *UnsupportedFeatureError
		if !asUnsupported(err, &unsupported) || unsupported.APIVersion != "v4" {
			t.Fatalf("expected unsupported v4 feature, got %v", err)
		}
		if _, err := client.PutBucketLifecycleHourly(context.Background(), "b", "rev", doc); err == nil || !IsUnsupportedFeature(err) {
			t.Fatalf("expected unsupported v4 feature from put, got %v", err)
		}
		if routed.Load() != 0 {
			t.Errorf("route called on old server")
		}
	})

	t.Run("invalid revision charset is rejected before request", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.1.0", nil)
		for _, revision := range []string{"bad revision", "bad\r\nX-Injected: 1", "bad\"quote", "bad;semi"} {
			if _, err := client.PutBucketLifecycleHourly(context.Background(), "b", revision, doc); err == nil || !strings.Contains(err.Error(), "invalid character") {
				t.Errorf("revision %q: expected charset error, got %v", revision, err)
			}
		}
		if routed.Load() != 0 {
			t.Errorf("route called for invalid revision")
		}
	})

	t.Run("invalid document rejected before request", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.1.0", nil)
		_, err := client.PutBucketLifecycleHourly(context.Background(), "b", "rev", `{"version":1,"rules":[],"extra":true}`)
		if err == nil || !strings.Contains(err.Error(), "unsupported field") {
			t.Fatalf("expected unsupported field error, got %v", err)
		}
		if routed.Load() != 0 {
			t.Errorf("route called for invalid document")
		}
	})
}

func TestNormalizeBucketLifecycleHourlyDocument(t *testing.T) {
	t.Run("strips revision and canonicalizes", func(t *testing.T) {
		got, err := NormalizeBucketLifecycleHourlyDocument(`{"revision":"r","rules":[],"version":1}`)
		if err != nil {
			t.Fatalf("normalize: %v", err)
		}
		if got != `{"version":1,"rules":[]}` {
			t.Errorf("got = %q", got)
		}
	})
	for name, input := range map[string]string{
		"empty":         "",
		"not json":      "not-json",
		"truncated":     "{",
		"array":         "[]",
		"missing rules": `{"version":1}`,
		"missing ver":   `{"rules":[]}`,
	} {
		if _, err := NormalizeBucketLifecycleHourlyDocument(input); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestBucketLifecycleHourlySemanticEquality(t *testing.T) {
	pretty := `{
  "rules": [
    {
      "filter": {"prefix": "cache/"},
      "hours": 6,
      "status": "Enabled",
      "id": "cache"
    }
  ],
  "revision": "rev-1",
  "version": 1
}`
	canonical := `{"version":1,"rules":[{"id":"cache","status":"Enabled","hours":6,"filter":{"prefix":"cache/"}}]}`
	if !BucketLifecycleHourlyDocumentsEqual(pretty, canonical) {
		t.Error("pretty/reordered/revision-bearing document should equal canonical document")
	}
	if BucketLifecycleHourlyDocumentsEqual(`{"version":1,"rules":[{"id":"a","status":"Enabled","hours":1}]}`, canonical) {
		t.Error("different rules must not compare equal")
	}
	if BucketLifecycleHourlyDocumentsEqual("not-json", canonical) {
		t.Error("invalid document must not compare equal")
	}
}

func TestBucketLifecycleHourlyClientEmptyBodies(t *testing.T) {
	t.Run("empty GET body is an explicit error", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		if _, err := client.GetBucketLifecycleHourly(context.Background(), "b"); err == nil || !strings.Contains(err.Error(), "empty response body") {
			t.Fatalf("expected empty response error, got %v", err)
		}
	})

	t.Run("GET falls back to ETag when body omits revision", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("ETag", `"etag-revision"`)
			v110WriteJSON(w, http.StatusOK, `{"version":1,"rules":[]}`)
		})
		got, err := client.GetBucketLifecycleHourly(context.Background(), "b")
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if got.Revision != "etag-revision" {
			t.Errorf("revision = %q, want etag-revision", got.Revision)
		}
	})

	t.Run("GET rejects invalid JSON", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("{"))
		})
		if _, err := client.GetBucketLifecycleHourly(context.Background(), "b"); err == nil {
			t.Fatal("expected decode error")
		}
	})

	t.Run("empty PUT response re-reads a new revision", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodPut:
				w.WriteHeader(http.StatusOK)
			case http.MethodGet:
				v110WriteJSON(w, http.StatusOK, `{"version":1,"revision":"fresh-revision","rules":[]}`)
			default:
				t.Errorf("unexpected method %s", r.Method)
			}
		})
		got, err := client.PutBucketLifecycleHourly(context.Background(), "b", "stale-revision", `{"version":1,"rules":[]}`)
		if err != nil {
			t.Fatalf("put: %v", err)
		}
		if got.Revision != "fresh-revision" {
			t.Errorf("revision = %q, want fresh-revision", got.Revision)
		}
	})

	t.Run("empty PUT response with failed read-back is an error", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				w.WriteHeader(http.StatusOK)
				return
			}
			v110WriteAdminError(w, http.StatusForbidden, "AccessDenied", "no read")
		})
		if _, err := client.PutBucketLifecycleHourly(context.Background(), "b", "rev", `{"version":1,"rules":[]}`); err == nil || !strings.Contains(err.Error(), "reading the configuration back failed") {
			t.Fatalf("expected read-back failure, got %v", err)
		}
	})

	t.Run("non-empty PUT response without revision re-reads new revision", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodPut:
				v110WriteJSON(w, http.StatusOK, `{"version":1,"rules":[]}`)
			case http.MethodGet:
				v110WriteJSON(w, http.StatusOK, `{"version":1,"revision":"fresh-revision","rules":[]}`)
			default:
				t.Errorf("unexpected method %s", r.Method)
			}
		})
		got, err := client.PutBucketLifecycleHourly(context.Background(), "b", "stale-revision", `{"version":1,"rules":[]}`)
		if err != nil {
			t.Fatalf("put: %v", err)
		}
		if got.Revision != "fresh-revision" {
			t.Errorf("revision = %q, want fresh-revision", got.Revision)
		}
	})

	t.Run("non-empty PUT response without revision and failed read-back errors", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				v110WriteJSON(w, http.StatusOK, `{"version":1,"rules":[]}`)
				return
			}
			v110WriteAdminError(w, http.StatusForbidden, "AccessDenied", "no read")
		})
		if _, err := client.PutBucketLifecycleHourly(context.Background(), "b", "rev", `{"version":1,"rules":[]}`); err == nil {
			t.Fatal("expected an error")
		}
	})
}
