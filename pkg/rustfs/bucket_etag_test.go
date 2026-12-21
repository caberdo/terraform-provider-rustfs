// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestBucketETagAlgorithmClient(t *testing.T) {
	t.Run("get decodes override and no-override", func(t *testing.T) {
		for _, tc := range []struct {
			body string
			want string
		}{
			{`{"bucket":"b","algorithm":"xxh3"}`, "xxh3"},
			{`{"bucket":"b","algorithm":null}`, ""},
			{``, ""},
		} {
			client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/rustfs/admin/v3/bucket-etag/b" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(tc.body))
			})
			got, err := client.GetBucketETagAlgorithm(context.Background(), "b")
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			if got.Algorithm != tc.want {
				t.Errorf("algorithm = %q, want %q", got.Algorithm, tc.want)
			}
		}
	})

	t.Run("set sends algorithm and decodes response", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPut || r.URL.Path != "/rustfs/admin/v3/bucket-etag/b" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			body := v110DecodeJSONBody(t, r)
			if body["algorithm"] != "xxh3" {
				t.Errorf("body = %v", body)
			}
			v110WriteJSON(w, http.StatusOK, `{"bucket":"b","algorithm":"xxh3"}`)
		})
		got, err := client.SetBucketETagAlgorithm(context.Background(), "b", "xxh3")
		if err != nil {
			t.Fatalf("set: %v", err)
		}
		if got.Algorithm != "xxh3" || got.Bucket != "b" {
			t.Errorf("got = %+v", got)
		}
	})

	t.Run("set accepts empty echo and falls back to requested value", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		got, err := client.SetBucketETagAlgorithm(context.Background(), "b", "md5")
		if err != nil {
			t.Fatalf("set: %v", err)
		}
		if got.Algorithm != "md5" {
			t.Errorf("algorithm = %q", got.Algorithm)
		}
	})

	t.Run("delete succeeds and preserves NoSuchBucket", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete {
				t.Errorf("method = %s", r.Method)
			}
			v110WriteAdminError(w, http.StatusNotFound, "NoSuchBucket", "gone")
		})
		err := client.DeleteBucketETagAlgorithm(context.Background(), "b")
		if err == nil || !strings.Contains(err.Error(), "NoSuchBucket") {
			t.Fatalf("expected NoSuchBucket, got %v", err)
		}
		if IsUnsupportedFeature(err) {
			t.Error("a structured missing bucket must not become an unsupported-feature error")
		}
	})

	t.Run("delete succeeds", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete || r.URL.Path != "/rustfs/admin/v3/bucket-etag/b" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			w.WriteHeader(http.StatusOK)
		})
		if err := client.DeleteBucketETagAlgorithm(context.Background(), "b"); err != nil {
			t.Fatalf("delete: %v", err)
		}
		if routed.Load() != 1 {
			t.Errorf("routed = %d, want 1", routed.Load())
		}
	})

	t.Run("set invalid response JSON is reported", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("not-json"))
		})
		if _, err := client.SetBucketETagAlgorithm(context.Background(), "b", "xxh3"); err == nil {
			t.Fatal("expected a decode error")
		}
	})

	t.Run("set server failure is preserved", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusForbidden, "AccessDenied", "no config update")
		})
		if _, err := client.SetBucketETagAlgorithm(context.Background(), "b", "xxh3"); err == nil || IsUnsupportedFeature(err) || !IsAPIErrorCode(err, "AccessDenied") {
			t.Fatalf("expected AccessDenied, got %v", err)
		}
	})

	t.Run("empty bucket is rejected by every mutation", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.1.0", nil)
		if _, err := client.SetBucketETagAlgorithm(context.Background(), "", "xxh3"); err == nil {
			t.Fatal("expected an argument error from set")
		}
		if err := client.DeleteBucketETagAlgorithm(context.Background(), ""); err == nil {
			t.Fatal("expected an argument error from delete")
		}
		if routed.Load() != 0 {
			t.Errorf("route called for empty bucket")
		}
	})

	t.Run("get and set fill the bucket name when response omits it", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`{"algorithm":"md5"}`))
				return
			}
			_, _ = w.Write([]byte(`{"algorithm":"xxh3"}`))
		})
		got, err := client.GetBucketETagAlgorithm(context.Background(), "b")
		if err != nil || got.Bucket != "b" {
			t.Errorf("get = %+v err=%v", got, err)
		}
		set, err := client.SetBucketETagAlgorithm(context.Background(), "b", "xxh3")
		if err != nil || set.Bucket != "b" {
			t.Errorf("set = %+v err=%v", set, err)
		}
	})

	t.Run("old server rejects set and delete before the route", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.0.7", nil)
		if _, err := client.SetBucketETagAlgorithm(context.Background(), "b", "xxh3"); err == nil || !IsUnsupportedFeature(err) {
			t.Errorf("set error = %v", err)
		}
		if err := client.DeleteBucketETagAlgorithm(context.Background(), "b"); err == nil || !IsUnsupportedFeature(err) {
			t.Errorf("delete error = %v", err)
		}
		if routed.Load() != 0 {
			t.Errorf("route called on old server")
		}
	})

	t.Run("old server is rejected before the route", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.0.7", nil)
		_, err := client.GetBucketETagAlgorithm(context.Background(), "b")
		v110AssertUnsupportedRoute(t, err, "GET/PUT/DELETE /rustfs/admin/v3/bucket-etag/{bucket}")
		if routed.Load() != 0 {
			t.Errorf("route was called %d times on an old server", routed.Load())
		}
	})

	t.Run("501 is converted to unsupported feature", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "nightly", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusNotImplemented, "NotImplemented", "not implemented")
		})
		_, err := client.GetBucketETagAlgorithm(context.Background(), "b")
		v110AssertUnsupportedRoute(t, err, "GET/PUT/DELETE /rustfs/admin/v3/bucket-etag/{bucket}")
	})

	t.Run("invalid JSON decode is returned", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("not-json"))
		})
		if _, err := client.GetBucketETagAlgorithm(context.Background(), "b"); err == nil {
			t.Fatal("expected a decode error")
		}
	})

	t.Run("empty bucket is rejected", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.1.0", nil)
		if _, err := client.GetBucketETagAlgorithm(context.Background(), ""); err == nil {
			t.Fatal("expected an argument error")
		}
		if routed.Load() != 0 {
			t.Errorf("route called for empty bucket")
		}
	})
}
