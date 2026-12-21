// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"net/http"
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
