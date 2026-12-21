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

const poolMaintenanceStatusFixture = `{
  "epoch": 2,
  "active": true,
  "mode": "expand",
  "enteredAt": "2026-11-11T08:12:05Z",
  "enteredBy": "root",
  "reason": "add pool",
  "configLocked": true,
  "configFilePath": "/etc/default/rustfs",
  "configFileChanged": false,
  "canExitMaintenance": true,
  "readyForHotReload": true,
  "activePoolCount": 1,
  "activePools": [
    {"poolIndex": 0, "cmdLine": "/data"}
  ]
}`

func TestPoolAdminClientStatus(t *testing.T) {
	t.Run("decodes upstream camelCase status and derives per-pool state", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/rustfs/admin/v3/pools/maintenance/status" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			v110WriteJSON(w, http.StatusOK, poolMaintenanceStatusFixture)
		})
		status, err := client.GetPoolMaintenanceStatus(context.Background())
		if err != nil {
			t.Fatalf("status: %v", err)
		}
		if !status.Active || status.Mode != "expand" || !status.CanExitMaintenance || !status.ReadyForHotReload {
			t.Errorf("decoded status = %+v", status)
		}
		if len(status.Pools) != 1 || status.Pools[0].Name != "/data" || status.Pools[0].State != "maintenance" {
			t.Errorf("pools = %+v", status.Pools)
		}
		if status.RawJSON == "" {
			t.Error("raw json missing")
		}
	})

	t.Run("accepts explicit per-pool shape", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteJSON(w, http.StatusOK, `{"active":false,"pools":[{"name":"/data","state":"normal"}]}`)
		})
		status, err := client.GetPoolMaintenanceStatus(context.Background())
		if err != nil {
			t.Fatalf("status: %v", err)
		}
		if len(status.Pools) != 1 || status.Pools[0].Name != "/data" || status.Pools[0].State != "normal" {
			t.Errorf("pools = %+v", status.Pools)
		}
	})

	t.Run("unsupported route and old version", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "nightly", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusNotImplemented, "NotImplemented", "not implemented")
		})
		_, err := client.GetPoolMaintenanceStatus(context.Background())
		v110AssertUnsupportedRoute(t, err, "GET /rustfs/admin/v3/pools/maintenance/status")

		old, routed := v110NewVersionedAdmin(t, "refs/tags/1.0.7", nil)
		if _, err := old.GetPoolMaintenanceStatus(context.Background()); err == nil {
			t.Fatal("expected unsupported feature")
		}
		if routed.Load() != 0 {
			t.Errorf("route called on old server")
		}
	})
}

func TestPoolAdminClientMutations(t *testing.T) {
	t.Run("enter sends mode and decodes status", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v3/pools/maintenance/enter" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			body := v110DecodeJSONBody(t, r)
			if body["mode"] != "expand" || body["pool"] != "/data" {
				t.Errorf("body = %v", body)
			}
			v110WriteJSON(w, http.StatusOK, poolMaintenanceStatusFixture)
		})
		status, err := client.EnterPoolMaintenance(context.Background(), PoolMaintenanceEnterRequest{Pool: "/data", Mode: "expand"})
		if err != nil {
			t.Fatalf("enter: %v", err)
		}
		if !status.Active {
			t.Error("expected active status")
		}
	})

	t.Run("exit decodes hot reload response", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v3/pools/maintenance/exit" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			body := v110DecodeJSONBody(t, r)
			if body["pool"] != "/data" {
				t.Errorf("body = %v", body)
			}
			v110WriteJSON(w, http.StatusOK, `{"reloaded":true,"aborted":false,"maintenanceExited":true,"zeroDowntime":true,"previousGeneration":4,"newGeneration":5,"message":"ok","completedAt":"2026-11-11T08:20:00Z"}`)
		})
		result, err := client.ExitPoolMaintenance(context.Background(), PoolMaintenanceExitRequest{Pool: "/data"})
		if err != nil {
			t.Fatalf("exit: %v", err)
		}
		if !result.Reloaded || !result.MaintenanceExited || result.NewGeneration != 5 || result.Message != "ok" {
			t.Errorf("result = %+v", result)
		}
	})

	t.Run("reload omits absent fields and decodes", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v3/pools/reload" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			body := v110DecodeJSONBody(t, r)
			if len(body) != 0 {
				t.Errorf("body = %v, want empty object", body)
			}
			v110WriteJSON(w, http.StatusOK, `{"reloaded":true,"maintenanceExited":true,"newGeneration":7,"rawField":1}`)
		})
		result, err := client.ReloadPools(context.Background(), PoolReloadRequest{})
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		if !result.Reloaded || result.NewGeneration != 7 {
			t.Errorf("result = %+v", result)
		}
		if result.RawJSON == "" {
			t.Error("raw json missing")
		}
	})

	t.Run("structured conflict is preserved", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusConflict, "OperationAborted", "cluster is already in pool maintenance mode")
		})
		_, err := client.EnterPoolMaintenance(context.Background(), PoolMaintenanceEnterRequest{Mode: "expand"})
		if err == nil || IsUnsupportedFeature(err) || !IsAPIErrorCode(err, "OperationAborted") {
			t.Fatalf("expected OperationAborted APIError, got %v", err)
		}
	})
}

func TestPoolAdminClientReports(t *testing.T) {
	checkPayload := `{
	  "valid": true,
	  "canExitMaintenance": true,
	  "checkedAt": "2026-11-11T08:12:05Z",
	  "source": "request",
	  "mode": "expand",
	  "transitionKind": "expand",
	  "candidateVolumes": ["/data", "/data2"],
	  "errors": [],
	  "warnings": ["warn"],
	  "summary": "valid"
	}`
	t.Run("config check decodes report", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v3/pools/config/check" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			body := v110DecodeJSONBody(t, r)
			if body["volumesSpec"] != "/data" {
				t.Errorf("body = %v", body)
			}
			v110WriteJSON(w, http.StatusOK, checkPayload)
		})
		report, err := client.CheckPoolConfig(context.Background(), PoolConfigCheckRequest{VolumesSpec: "/data"})
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if !report.Valid || !report.CanExitMaintenance || report.TransitionKind != "expand" || report.Summary != "valid" {
			t.Errorf("report = %+v", report)
		}
		if len(report.CandidateVolumes) != 2 || len(report.Warnings) != 1 {
			t.Errorf("report lists = %+v", report)
		}
	})

	t.Run("preflight decodes nested config check", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/rustfs/admin/v3/pools/preflight" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			v110WriteJSON(w, http.StatusOK, `{"ready":true,"canExitMaintenance":true,"readyForHotReload":true,"checkedAt":"2026-11-11T08:12:05Z","maintenanceActive":true,"configCheck":`+checkPayload+`,"errors":[],"warnings":[],"summary":"ready"}`)
		})
		report, err := client.PreflightPoolReload(context.Background(), PoolConfigCheckRequest{})
		if err != nil {
			t.Fatalf("preflight: %v", err)
		}
		if !report.Ready || !report.ReadyForHotReload || !report.MaintenanceActive || report.ConfigCheckValid == nil || !*report.ConfigCheckValid {
			t.Errorf("report = %+v", report)
		}
	})

	t.Run("unsupported config check route", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "nightly", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusNotImplemented, "NotImplemented", "not implemented")
		})
		_, err := client.CheckPoolConfig(context.Background(), PoolConfigCheckRequest{})
		v110AssertUnsupportedRoute(t, err, "POST /rustfs/admin/v3/pools/config/check")
	})

	t.Run("old server rejects reload", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.0.7", nil)
		_, err := client.ReloadPools(context.Background(), PoolReloadRequest{})
		v110AssertUnsupportedRoute(t, err, "POST /rustfs/admin/v3/pools/reload")
		if routed.Load() != 0 {
			t.Errorf("route called on old server")
		}
	})
}

func TestPoolAdminFeatureSpecs(t *testing.T) {
	specs := map[Feature]string{
		FeaturePoolMaintenanceStatus: "GET /rustfs/admin/v3/pools/maintenance/status",
		FeaturePoolMaintenanceEnter:  "POST /rustfs/admin/v3/pools/maintenance/enter",
		FeaturePoolMaintenanceExit:   "POST /rustfs/admin/v3/pools/maintenance/exit",
		FeaturePoolConfigCheck:       "POST /rustfs/admin/v3/pools/config/check",
		FeaturePoolPreflight:         "POST /rustfs/admin/v3/pools/preflight",
		FeaturePoolsReload:           "POST /rustfs/admin/v3/pools/reload",
	}
	for feature, route := range specs {
		if got := feature.Route(); got != route {
			t.Errorf("%s route = %q, want %q", feature, got, route)
		}
		spec := featureSpecFor(feature)
		if spec.minVersion == nil || spec.minVersion.String() != "1.1.0" || spec.apiVersion() != "v3" {
			t.Errorf("%s spec = %+v", feature, spec)
		}
	}
}

func TestPoolAdminDecodeHelpers(t *testing.T) {
	t.Run("decodeJSONObject validates object shape", func(t *testing.T) {
		if _, err := decodeJSONObject([]byte(`{"a":1}`)); err != nil {
			t.Fatalf("valid object failed: %v", err)
		}
		for name, raw := range map[string]string{
			"empty":   "  ",
			"null":    "null",
			"array":   "[]",
			"string":  `"x"`,
			"invalid": "{",
		} {
			if _, err := decodeJSONObject([]byte(raw)); err == nil {
				t.Errorf("%s: expected an error", name)
			}
		}
	})

	t.Run("rawStringFromValue handles strings and non-strings", func(t *testing.T) {
		if got, ok := rawStringFromValue([]byte(`"maintenance"`)); !ok || got != "maintenance" {
			t.Errorf("got = %q ok=%v", got, ok)
		}
		for _, raw := range []string{`null`, `123`, `{}`} {
			if _, ok := rawStringFromValue([]byte(raw)); ok {
				t.Errorf("raw %s unexpectedly decoded as string", raw)
			}
		}
	})

	t.Run("decodePoolList keyed map is sorted and handles nested/string values", func(t *testing.T) {
		pools, err := decodePoolList([]byte(`{"/z":{"state":"normal"},"/a":"maintenance","/m":null}`), false)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(pools) != 3 {
			t.Fatalf("pools = %+v", pools)
		}
		if pools[0].Name != "/a" || pools[0].State != "maintenance" ||
			pools[1].Name != "/m" || pools[1].State != "normal" ||
			pools[2].Name != "/z" || pools[2].State != "normal" {
			t.Errorf("pools = %+v", pools)
		}
	})

	t.Run("decodePoolList array derives state from active flag and bool fields", func(t *testing.T) {
		pools, err := decodePoolList([]byte(`[{"cmdLine":"/data"},{"name":"/other","maintenance":true},{"name":"/third","status":"ACTIVE"}]`), true)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(pools) != 3 || pools[0].State != "maintenance" || pools[1].State != "maintenance" || pools[2].State != "maintenance" {
			t.Errorf("pools = %+v", pools)
		}
		pools, err = decodePoolList([]byte(`[{"name":"/data","state":""}]`), false)
		if err != nil || len(pools) != 1 || pools[0].State != "normal" {
			t.Errorf("empty state pools = %+v err=%v", pools, err)
		}
	})

	t.Run("decodePoolList invalid and empty shapes", func(t *testing.T) {
		for _, raw := range []string{"", "null"} {
			pools, err := decodePoolList([]byte(raw), false)
			if err != nil || len(pools) != 0 {
				t.Errorf("raw %q: pools=%+v err=%v", raw, pools, err)
			}
		}
		if _, err := decodePoolList([]byte(`"bad"`), false); err == nil {
			t.Error("expected an error for a scalar list")
		}
	})

	t.Run("decodePoolMaintenanceStatus accepts top-level array and snake_case keys", func(t *testing.T) {
		status, err := decodePoolMaintenanceStatus([]byte(`[{"name":"/data","state":"maintenance"}]`))
		if err != nil || len(status.Pools) != 1 || status.Pools[0].State != "maintenance" {
			t.Fatalf("array status = %+v err=%v", status, err)
		}
		status, err = decodePoolMaintenanceStatus([]byte(`{"maintenance_active":true,"entered_at":"2026-11-11T08:00:00Z","active_pools":null}`))
		if err != nil || !status.Active || status.EnteredAt == nil || *status.EnteredAt != "2026-11-11T08:00:00Z" {
			t.Fatalf("snake status = %+v err=%v", status, err)
		}
		status, err = decodePoolMaintenanceStatus([]byte(`{"pools":{"/b":{"state":"normal"},"/a":{"state":"maintenance"}}}`))
		if err != nil || len(status.Pools) != 2 || status.Pools[0].Name != "/a" {
			t.Fatalf("keyed status = %+v err=%v", status, err)
		}
	})

	t.Run("decodePoolMaintenanceStatus rejects empty, null and invalid activePools", func(t *testing.T) {
		for name, raw := range map[string]string{
			"empty":        "",
			"whitespace":   "  ",
			"null":         "null",
			"invalid json": "{",
			"bad pools":    `{"activePools":"not-a-list"}`,
		} {
			if _, err := decodePoolMaintenanceStatus([]byte(raw)); err == nil {
				t.Errorf("%s: expected an error", name)
			}
		}
	})

	t.Run("exceptionally tolerant per-pool decode ignores malformed explicit pools", func(t *testing.T) {
		status, err := decodePoolMaintenanceStatus([]byte(`{"pools":"bad","activePools":[{"cmdLine":"/data"}]}`))
		if err != nil {
			t.Fatalf("status: %v", err)
		}
		if len(status.Pools) != 1 || status.Pools[0].Name != "/data" {
			t.Errorf("pools = %+v", status.Pools)
		}
	})
}

func TestPoolAdminRawHelpersRejectWrongTypes(t *testing.T) {
	object := map[string]json.RawMessage{
		"string": json.RawMessage(`123`),
		"bool":   json.RawMessage(`"yes"`),
		"uint":   json.RawMessage(`-1`),
		"int":    json.RawMessage(`"x"`),
		"slice":  json.RawMessage(`{"a":1}`),
	}
	if _, ok := rawString(object, "string"); ok {
		t.Error("rawString accepted a number")
	}
	if _, ok := rawBool(object, "bool"); ok {
		t.Error("rawBool accepted a string")
	}
	if got := rawUint64(object, "uint"); got != 0 {
		t.Errorf("rawUint64 = %d", got)
	}
	if got := rawInt(object, "int"); got != 0 {
		t.Errorf("rawInt = %d", got)
	}
	if got := rawStringSlice(object, "slice"); got != nil {
		t.Errorf("rawStringSlice = %v", got)
	}
}

func TestPoolAdminAdditionalDecodeBranches(t *testing.T) {
	if _, err := decodePoolMaintenanceStatus([]byte(`[123]`)); err == nil {
		t.Error("expected invalid top-level array error")
	}
	pools, err := decodePoolList([]byte(`[{"name":"/data","maintenance":false}]`), true)
	if err != nil || len(pools) != 1 || pools[0].State != "normal" {
		t.Errorf("pools = %+v err=%v", pools, err)
	}
	report, err := decodePoolPreflightReport([]byte(`{"ready":true,"configCheck":"bad"}`))
	if err != nil || report.ConfigCheck != nil || report.ConfigCheckValid != nil {
		t.Errorf("report = %+v err=%v", report, err)
	}
}

func TestPoolAdminDecodeReports(t *testing.T) {
	t.Run("config check verdict fallback and empty/null errors", func(t *testing.T) {
		report, err := decodePoolConfigCheckReport([]byte(`{"verdict":"pass","messages":["m"],"errors":[],"warnings":[]}`))
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if !report.Valid || report.Verdict != "pass" || len(report.Messages) != 1 {
			t.Errorf("report = %+v", report)
		}
		report, err = decodePoolConfigCheckReport([]byte(`{"valid":false,"verdict":"invalid","checked_at":"t","can_exit_maintenance":true}`))
		if err != nil || report.Valid || report.Verdict != "invalid" || report.CheckedAt != "t" || !report.CanExitMaintenance {
			t.Errorf("report = %+v err=%v", report, err)
		}
		for _, raw := range []string{"", "null", "{", "[]"} {
			if _, err := decodePoolConfigCheckReport([]byte(raw)); err == nil {
				t.Errorf("raw %q: expected an error", raw)
			}
		}
	})

	t.Run("preflight decodes nested check and rejects malformed bodies", func(t *testing.T) {
		report, err := decodePoolPreflightReport([]byte(`{"ready":true,"config_check":{"valid":true},"errors":["e"],"warnings":["w"],"summary":"s"}`))
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if !report.Ready || report.ConfigCheckValid == nil || !*report.ConfigCheckValid || report.ConfigCheck == nil {
			t.Errorf("report = %+v", report)
		}
		report, err = decodePoolPreflightReport([]byte(`{"ready":false,"configCheck":null}`))
		if err != nil || report.Ready || report.ConfigCheck != nil || report.ConfigCheckValid != nil {
			t.Errorf("report = %+v err=%v", report, err)
		}
		for _, raw := range []string{"", "null", "{", "[]"} {
			if _, err := decodePoolPreflightReport([]byte(raw)); err == nil {
				t.Errorf("raw %q: expected an error", raw)
			}
		}
	})

	t.Run("reload result tolerates empty and rejects invalid", func(t *testing.T) {
		result, err := decodePoolReloadResult(nil)
		if err != nil || result.RawJSON != "" {
			t.Errorf("result = %+v err=%v", result, err)
		}
		if _, err := decodePoolReloadResult([]byte(`{"reloaded":true,"maintenance_exited":true}`)); err != nil {
			t.Fatalf("snake reload failed: %v", err)
		}
		if _, err := decodePoolReloadResult([]byte("{")); err == nil {
			t.Error("expected invalid JSON error")
		}
	})

	t.Run("marshalPoolRequest normalizes nil and falls back for unmarshalable values", func(t *testing.T) {
		if body := marshalPoolRequest(nil); string(body) != "{}" {
			t.Errorf("nil body = %q", body)
		}
		var typedNil *PoolReloadRequest
		if body := marshalPoolRequest(typedNil); string(body) != "{}" {
			t.Errorf("typed nil body = %q", body)
		}
		if body := marshalPoolRequest(make(chan int)); string(body) != "{}" {
			t.Errorf("channel body = %q, want {}", body)
		}
	})

	t.Run("decodeJSONObject truncates huge body previews", func(t *testing.T) {
		huge := strings.Repeat("x", 10000)
		_, err := decodeJSONObject([]byte(huge))
		if err == nil {
			t.Fatal("expected an error")
		}
		if len(err.Error()) > 200 || !strings.Contains(err.Error(), "...") {
			t.Errorf("error is not truncated: len=%d %q", len(err.Error()), err.Error())
		}
	})

	t.Run("config check derives invalid verdict when valid is false", func(t *testing.T) {
		report, err := decodePoolConfigCheckReport([]byte(`{"valid":false}`))
		if err != nil || report.Verdict != "invalid" {
			t.Errorf("report = %+v err=%v", report, err)
		}
	})
}

func TestPoolAdminClientEmptyResponses(t *testing.T) {
	t.Run("status empty and null bodies fail explicitly", func(t *testing.T) {
		for name, body := range map[string]string{"empty": "", "null": "null"} {
			client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(body))
			})
			if _, err := client.GetPoolMaintenanceStatus(context.Background()); err == nil {
				t.Errorf("%s: expected an error", name)
			}
		}
	})

	t.Run("enter empty and null bodies fail explicitly", func(t *testing.T) {
		for name, body := range map[string]string{"empty": "", "null": "null"} {
			client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(body))
			})
			if _, err := client.EnterPoolMaintenance(context.Background(), PoolMaintenanceEnterRequest{Mode: "expand"}); err == nil {
				t.Errorf("%s: expected an error", name)
			}
		}
	})

	t.Run("exit and reload reject invalid JSON", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{"))
		})
		if _, err := client.ExitPoolMaintenance(context.Background(), PoolMaintenanceExitRequest{}); err == nil {
			t.Error("expected exit decode error")
		}
		if _, err := client.ReloadPools(context.Background(), PoolReloadRequest{}); err == nil {
			t.Error("expected reload decode error")
		}
	})
}

func TestPoolAdminClientErrorBranches(t *testing.T) {
	t.Run("reports and preflight return server failures", func(t *testing.T) {
		for name, call := range map[string]func(RustfsAdmin) error{
			"config check": func(c RustfsAdmin) error {
				_, err := c.CheckPoolConfig(context.Background(), PoolConfigCheckRequest{})
				return err
			},
			"preflight": func(c RustfsAdmin) error {
				_, err := c.PreflightPoolReload(context.Background(), PoolConfigCheckRequest{})
				return err
			},
		} {
			t.Run(name, func(t *testing.T) {
				client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
					v110WriteAdminError(w, http.StatusForbidden, "AccessDenied", "nope")
				})
				err := call(client)
				if err == nil || IsUnsupportedFeature(err) || !IsAPIErrorCode(err, "AccessDenied") {
					t.Fatalf("expected AccessDenied APIError, got %v", err)
				}

				client, _ = v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
					_, _ = w.Write([]byte("{"))
				})
				if err := call(client); err == nil {
					t.Errorf("expected decode error")
				}
			})
		}
	})

	t.Run("exit and reload return server failures", func(t *testing.T) {
		client, _ := v110NewVersionedAdmin(t, "refs/tags/1.1.0", func(w http.ResponseWriter, r *http.Request) {
			v110WriteAdminError(w, http.StatusForbidden, "AccessDenied", "nope")
		})
		if _, err := client.ExitPoolMaintenance(context.Background(), PoolMaintenanceExitRequest{}); err == nil || IsUnsupportedFeature(err) || !IsAPIErrorCode(err, "AccessDenied") {
			t.Errorf("exit error = %v", err)
		}
		if _, err := client.ReloadPools(context.Background(), PoolReloadRequest{}); err == nil || IsUnsupportedFeature(err) || !IsAPIErrorCode(err, "AccessDenied") {
			t.Errorf("reload error = %v", err)
		}
	})

	t.Run("enter rejects old server before route", func(t *testing.T) {
		client, routed := v110NewVersionedAdmin(t, "refs/tags/1.0.7", nil)
		_, err := client.EnterPoolMaintenance(context.Background(), PoolMaintenanceEnterRequest{Mode: "expand"})
		v110AssertUnsupportedRoute(t, err, "POST /rustfs/admin/v3/pools/maintenance/enter")
		if routed.Load() != 0 {
			t.Errorf("route called on old server")
		}
	})

	t.Run("all report features reject old servers", func(t *testing.T) {
		calls := map[Feature]func(RustfsAdmin) error{
			FeaturePoolMaintenanceStatus: func(c RustfsAdmin) error {
				_, err := c.GetPoolMaintenanceStatus(context.Background())
				return err
			},
			FeaturePoolMaintenanceEnter: func(c RustfsAdmin) error {
				_, err := c.EnterPoolMaintenance(context.Background(), PoolMaintenanceEnterRequest{Mode: "expand"})
				return err
			},
			FeaturePoolMaintenanceExit: func(c RustfsAdmin) error {
				_, err := c.ExitPoolMaintenance(context.Background(), PoolMaintenanceExitRequest{})
				return err
			},
			FeaturePoolConfigCheck: func(c RustfsAdmin) error {
				_, err := c.CheckPoolConfig(context.Background(), PoolConfigCheckRequest{})
				return err
			},
			FeaturePoolPreflight: func(c RustfsAdmin) error {
				_, err := c.PreflightPoolReload(context.Background(), PoolConfigCheckRequest{})
				return err
			},
			FeaturePoolsReload: func(c RustfsAdmin) error {
				_, err := c.ReloadPools(context.Background(), PoolReloadRequest{})
				return err
			},
		}
		for feature, call := range calls {
			t.Run(string(feature), func(t *testing.T) {
				client, routed := v110NewVersionedAdmin(t, "refs/tags/1.0.7", nil)
				err := call(client)
				if err == nil || !IsUnsupportedFeature(err) {
					t.Fatalf("expected unsupported feature, got %v", err)
				}
				if routed.Load() != 0 {
					t.Errorf("route called on old server")
				}
			})
		}
	})
}
