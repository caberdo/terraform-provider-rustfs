// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestStorageUnitsClient(t *testing.T) {
	t.Run("get decodes mode", func(t *testing.T) {
		for _, want := range []string{"binary", "decimal"} {
			client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/rustfs/admin/v3/storage-units" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				v110WriteJSON(w, http.StatusOK, `{"mode":"`+want+`","can_update":true}`)
			})
			got, err := client.GetStorageUnits(context.Background())
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			if got.Units != want {
				t.Errorf("units = %q, want %q", got.Units, want)
			}
		}
	})

	t.Run("set sends mode and decodes response", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPut || r.URL.Path != "/rustfs/admin/v3/storage-units" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			body := v110DecodeJSONBody(t, r)
			if body["mode"] != "decimal" {
				t.Errorf("body = %v", body)
			}
			v110WriteJSON(w, http.StatusOK, `{"mode":"decimal","can_update":true}`)
		})
		got, err := client.SetStorageUnits(context.Background(), "decimal")
		if err != nil {
			t.Fatalf("set: %v", err)
		}
		if got.Units != "decimal" {
			t.Errorf("units = %q", got.Units)
		}
	})

	t.Run("set fills missing mode from requested value", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteJSON(w, http.StatusOK, `{"mode":"","can_update":true}`)
		})
		got, err := client.SetStorageUnits(context.Background(), "decimal")
		if err != nil || got.Units != "decimal" {
			t.Errorf("set = %+v err=%v", got, err)
		}
	})

	t.Run("set accepts empty echo", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		got, err := client.SetStorageUnits(context.Background(), "binary")
		if err != nil {
			t.Fatalf("set: %v", err)
		}
		if got.Units != "binary" {
			t.Errorf("units = %q", got.Units)
		}
	})

	t.Run("405 is unsupported", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "nightly", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusMethodNotAllowed)
		})
		_, err := client.GetStorageUnits(context.Background())
		v110AssertUnsupportedRoute(t, err, "GET/PUT /rustfs/admin/v3/storage-units")
	})

	t.Run("unmarshal accepts units alias and rejects invalid", func(t *testing.T) {
		var alias StorageUnits
		if err := json.Unmarshal([]byte(`{"units":"decimal","can_update":true}`), &alias); err != nil {
			t.Fatalf("unmarshal alias: %v", err)
		}
		if alias.Units != "decimal" {
			t.Errorf("units = %q, want decimal", alias.Units)
		}
		var mode StorageUnits
		if err := json.Unmarshal([]byte(`{"mode":"binary"}`), &mode); err != nil {
			t.Fatalf("unmarshal mode: %v", err)
		}
		if mode.Units != "binary" {
			t.Errorf("units = %q, want binary", mode.Units)
		}
		if err := json.Unmarshal([]byte(`not-json`), &mode); err == nil {
			t.Fatal("expected invalid JSON to fail")
		}
	})

	t.Run("empty get body returns zero setting", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		got, err := client.GetStorageUnits(context.Background())
		if err != nil || got.Units != "" {
			t.Errorf("get = %+v err=%v", got, err)
		}
	})

	t.Run("unmarshal method rejects invalid JSON directly", func(t *testing.T) {
		var units StorageUnits
		if err := units.UnmarshalJSON([]byte("not-json")); err == nil {
			t.Fatal("expected UnmarshalJSON error")
		}
	})

	t.Run("old server rejects set before PUT", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.0.7", nil)
		if _, err := client.SetStorageUnits(context.Background(), "decimal"); err == nil || !IsUnsupportedFeature(err) {
			t.Errorf("set error = %v", err)
		}
		if routed.Load() != 0 {
			t.Errorf("route called on old server")
		}
	})

	t.Run("set invalid response JSON is reported", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("not-json"))
		})
		if _, err := client.SetStorageUnits(context.Background(), "decimal"); err == nil || !strings.Contains(err.Error(), "decode storage units update") {
			t.Fatalf("expected decode error, got %v", err)
		}
	})

	t.Run("server failure is returned", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusForbidden, "AccessDenied", "no config update")
		})
		if _, err := client.SetStorageUnits(context.Background(), "decimal"); err == nil || !strings.Contains(err.Error(), "AccessDenied") {
			t.Fatalf("expected AccessDenied, got %v", err)
		}
	})

	t.Run("old server is rejected before the route", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.0.7", nil)
		if _, err := client.GetStorageUnits(context.Background()); err == nil {
			t.Fatal("expected unsupported feature")
		}
		if routed.Load() != 0 {
			t.Errorf("route called on old server")
		}
	})

	t.Run("invalid JSON decode is returned", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("{"))
		})
		if _, err := client.GetStorageUnits(context.Background()); err == nil {
			t.Fatal("expected a decode error")
		}
	})
}
