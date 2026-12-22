// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

func TestGetTierMutation(t *testing.T) {
	const payload = `{"mutationId":"4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b","tier":"COLD","kind":"edit","state":"scanning","progressSeq":7,"idleMillis":12,"future":true}`
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, payload)
	})
	mutation, err := server.client.GetTierMutation(context.Background(), "COLD")
	if err != nil {
		t.Fatalf("GetTierMutation: %v", err)
	}
	calls := server.callsTo(http.MethodGet, "/rustfs/admin/v3/tier/COLD/mutation")
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if !mutation.Present || mutation.MutationID != "4a1c2b3c-4d5e-6f70-8a9b-0c1d2e3f4a5b" || mutation.Tier != "COLD" ||
		mutation.Kind != "edit" || mutation.State != "scanning" ||
		mutation.ProgressSeq == nil || *mutation.ProgressSeq != 7 ||
		mutation.IdleMillis == nil || *mutation.IdleMillis != 12 {
		t.Errorf("mutation = %+v", mutation)
	}
	if mutation.RawJSON != payload {
		t.Errorf("RawJSON = %q", mutation.RawJSON)
	}
}

func TestTierMutationNullableProgressFields(t *testing.T) {
	t.Run("mutation id only leaves progress and idle absent", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"mutationId":"m-1"}`)
		})
		mutation, err := server.client.GetTierMutation(context.Background(), "COLD")
		if err != nil {
			t.Fatalf("GetTierMutation: %v", err)
		}
		if mutation.MutationID != "m-1" || mutation.ProgressSeq != nil || mutation.IdleMillis != nil {
			t.Errorf("mutation = %+v, want absent progress/idle pointers", mutation)
		}
	})

	t.Run("explicit zero values stay present", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"mutationId":"m-1","progressSeq":0,"idleMillis":0}`)
		})
		mutation, err := server.client.GetTierMutation(context.Background(), "COLD")
		if err != nil {
			t.Fatalf("GetTierMutation: %v", err)
		}
		if mutation.ProgressSeq == nil || *mutation.ProgressSeq != 0 ||
			mutation.IdleMillis == nil || *mutation.IdleMillis != 0 {
			t.Errorf("mutation = %+v, want explicit zero pointers", mutation)
		}
	})

	t.Run("null values stay absent", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"mutationId":"m-1","progressSeq":null,"idleMillis":null}`)
		})
		mutation, err := server.client.GetTierMutation(context.Background(), "COLD")
		if err != nil {
			t.Fatalf("GetTierMutation: %v", err)
		}
		if mutation.ProgressSeq != nil || mutation.IdleMillis != nil {
			t.Errorf("mutation = %+v, want null progress/idle pointers", mutation)
		}
	})
}

func TestGetTierMutationByIDAcceptsSnakeCaseAndEscapes(t *testing.T) {
	const payload = `{"mutation_id":"m-1","tier_name":"cold tier","operation":"remove","status":"committed","progress_seq":"3","idle_millis":"45"}`
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, payload)
	})
	mutation, err := server.client.GetTierMutationByID(context.Background(), "cold tier", "m/1")
	if err != nil {
		t.Fatalf("GetTierMutationByID: %v", err)
	}
	calls := server.callsTo(http.MethodGet, "/rustfs/admin/v3/tier/cold tier/mutations/m/1")
	if len(calls) != 1 {
		t.Fatalf("un-escaped request not found: %+v", server.calls())
	}
	if mutation.MutationID != "m-1" || mutation.Kind != "remove" || mutation.State != "committed" ||
		mutation.ProgressSeq == nil || *mutation.ProgressSeq != 3 ||
		mutation.IdleMillis == nil || *mutation.IdleMillis != 45 {
		t.Errorf("mutation = %+v", mutation)
	}
}

func TestCancelTierMutation(t *testing.T) {
	const payload = `{"mutationId":"m-1","tier":"COLD","kind":"edit","state":"cancelling","progressSeq":2,"idleMillis":0}`
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("method = %s, want DELETE", r.Method)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, payload)
	})
	mutation, err := server.client.CancelTierMutation(context.Background(), "COLD", "m-1")
	if err != nil {
		t.Fatalf("CancelTierMutation: %v", err)
	}
	if !mutation.Present || mutation.State != "cancelling" || mutation.RawJSON != payload ||
		mutation.ProgressSeq == nil || *mutation.ProgressSeq != 2 {
		t.Errorf("mutation = %+v", mutation)
	}
	if len(server.callsTo(http.MethodDelete, "/rustfs/admin/v3/tier/COLD/mutations/m-1")) != 1 {
		t.Errorf("missing DELETE request: %+v", server.calls())
	}
}

func TestTierMutationEmptyBody(t *testing.T) {
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mutation, err := server.client.GetTierMutation(context.Background(), "COLD")
	if err != nil {
		t.Fatalf("GetTierMutation: %v", err)
	}
	if mutation.Present || mutation.RawJSON != "" || mutation.MutationID != "" || mutation.ProgressSeq != nil {
		t.Errorf("mutation = %+v, want absent zero document", mutation)
	}
}

func TestTierMutationBareNotFoundIsMissingNotUnsupported(t *testing.T) {
	t.Run("GET by id bare 404", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `not found`)
		})
		_, err := server.client.GetTierMutationByID(context.Background(), "COLD", "missing")
		var apiErr *rustfs.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
			t.Fatalf("err = %v, want structured 404 *APIError", err)
		}
		if rustfs.IsUnsupportedFeature(err) {
			t.Error("a bare 404 after the version gate must not be reported as unsupported")
		}
	})

	t.Run("DELETE cancel bare 404", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `not found`)
		})
		_, err := server.client.CancelTierMutation(context.Background(), "COLD", "missing")
		var apiErr *rustfs.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
			t.Fatalf("err = %v, want structured 404 *APIError", err)
		}
		if rustfs.IsUnsupportedFeature(err) {
			t.Error("a bare 404 after the version gate must not be reported as unsupported")
		}
	})
}

func TestTierMutationErrors(t *testing.T) {
	t.Run("missing mutation keeps structured code", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `<Error><Code>TierMutationNotFound</Code><Message>No matching tier mutation</Message></Error>`)
		})
		_, err := server.client.GetTierMutationByID(context.Background(), "COLD", "missing")
		if !rustfs.IsAPIErrorCode(err, "TierMutationNotFound") {
			t.Fatalf("err = %v, want TierMutationNotFound", err)
		}
		if rustfs.IsUnsupportedFeature(err) {
			t.Error("a missing mutation must not be reported as unsupported")
		}
	})

	t.Run("403 AccessDenied preserved", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, s3XML("AccessDenied", "requires admin:ListTierAction"))
		})
		_, err := server.client.GetTierMutation(context.Background(), "COLD")
		var apiErr *rustfs.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "AccessDenied" {
			t.Fatalf("err = %v, want structured AccessDenied", err)
		}
	})

	t.Run("501 is version-aware unsupported", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = io.WriteString(w, notImplementedBody)
		})
		_, err := server.client.CancelTierMutation(context.Background(), "COLD", "m-1")
		var unsupported *rustfs.UnsupportedFeatureError
		if !errors.As(err, &unsupported) || unsupported.Route != "DELETE /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}" {
			t.Fatalf("err = %v, want unsupported cancel route", err)
		}
		if unsupported.MinVersion == nil || unsupported.MinVersion.String() != "1.1.0" {
			t.Errorf("MinVersion = %v", unsupported.MinVersion)
		}
	})

	t.Run("500 preserved", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, s3XML("InternalError", "boom"))
		})
		_, err := server.client.GetTierMutationByID(context.Background(), "COLD", "m-1")
		var apiErr *rustfs.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusInternalServerError {
			t.Fatalf("err = %v, want structured 500", err)
		}
	})

	t.Run("decode error", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{not json`)
		})
		if _, err := server.client.GetTierMutation(context.Background(), "COLD"); err == nil {
			t.Fatal("expected decode error")
		}
	})

	t.Run("1.0.x gated before the request", func(t *testing.T) {
		server := newFeatureRouteServer(t, "1.0.5", func(w http.ResponseWriter, r *http.Request) {
			t.Error("tier mutation route must not be called on 1.0.5")
			w.WriteHeader(http.StatusInternalServerError)
		})
		_, err := server.client.GetTierMutation(context.Background(), "COLD")
		var unsupported *rustfs.UnsupportedFeatureError
		if !errors.As(err, &unsupported) || unsupported.Feature != rustfs.FeatureTierMutationLatest {
			t.Fatalf("err = %v", err)
		}
		if len(server.callsTo(http.MethodGet, "/rustfs/admin/v3/tier/COLD/mutation")) != 0 {
			t.Error("route was called despite version gate")
		}
	})
}

func TestTierMutationFeatureSpecs(t *testing.T) {
	cases := map[rustfs.Feature]string{
		rustfs.FeatureTierMutationLatest: "GET /rustfs/admin/v3/tier/{tier}/mutation",
		rustfs.FeatureTierMutationByID:   "GET /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}",
		rustfs.FeatureTierMutationCancel: "DELETE /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}",
	}
	for feature, want := range cases {
		if got := feature.Route(); got != want {
			t.Errorf("%s route = %q, want %q", feature, got, want)
		}
	}
}

func TestTierMutationEscapingFullPath(t *testing.T) {
	var escaped string
	server := newFeatureRouteServer(t, "1.1.0", func(w http.ResponseWriter, r *http.Request) {
		escaped = r.URL.EscapedPath()
		_, _ = io.WriteString(w, `{"mutationId":"m-1","kind":"add","state":"scanning"}`)
	})
	if _, err := server.client.GetTierMutationByID(context.Background(), "cold tier", "m 1"); err != nil {
		t.Fatalf("GetTierMutationByID: %v", err)
	}
	if !strings.Contains(escaped, "/tier/cold%20tier/mutations/m%201") {
		t.Errorf("escaped path = %q", escaped)
	}
}
