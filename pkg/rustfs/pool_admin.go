// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// The pool hot-reload control plane was added in RustFS 1.1.0 under the admin
// v3 namespace. It requires the admin:Decommission permission (the status route
// also accepts admin:ServerInfo).
const (
	FeaturePoolMaintenanceStatus Feature = "pool maintenance status"
	FeaturePoolMaintenanceEnter  Feature = "pool maintenance enter"
	FeaturePoolMaintenanceExit   Feature = "pool maintenance exit"
	FeaturePoolConfigCheck       Feature = "pool config check"
	FeaturePoolPreflight         Feature = "pool preflight"
	FeaturePoolsReload           Feature = "pools reload"
)

func init() {
	minVersion := &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"}
	registerFeature(FeaturePoolMaintenanceStatus, featureSpec{
		route:      "GET /rustfs/admin/v3/pools/maintenance/status",
		minVersion: minVersion,
	})
	registerFeature(FeaturePoolMaintenanceEnter, featureSpec{
		route:      "POST /rustfs/admin/v3/pools/maintenance/enter",
		minVersion: minVersion,
	})
	registerFeature(FeaturePoolMaintenanceExit, featureSpec{
		route:      "POST /rustfs/admin/v3/pools/maintenance/exit",
		minVersion: minVersion,
	})
	registerFeature(FeaturePoolConfigCheck, featureSpec{
		route:      "POST /rustfs/admin/v3/pools/config/check",
		minVersion: minVersion,
	})
	registerFeature(FeaturePoolPreflight, featureSpec{
		route:      "POST /rustfs/admin/v3/pools/preflight",
		minVersion: minVersion,
	})
	registerFeature(FeaturePoolsReload, featureSpec{
		route:      "POST /rustfs/admin/v3/pools/reload",
		minVersion: minVersion,
	})
}

// PoolMaintenancePool is one pool entry in the maintenance status view. The
// RustFS 1.1.0 status route models maintenance deployment-wide; when a server
// reports an explicit per-pool list, its name/state is preserved here, and
// otherwise active_pools is flattened to name = cmdLine with state derived from
// the global active flag.
type PoolMaintenancePool struct {
	Name  string
	State string
}

// PoolMaintenanceStatus is the answer of
// GET /rustfs/admin/v3/pools/maintenance/status.
type PoolMaintenanceStatus struct {
	RawJSON string

	Epoch              uint64
	Active             bool
	Mode               string
	EnteredAt          *string
	EnteredBy          *string
	Reason             *string
	ConfigLocked       bool
	ConfigFilePath     *string
	ConfigFileChanged  bool
	LockedVolumes      []string
	ActiveVolumes      []string
	ActivePoolCount    int
	TopologyGeneration uint64
	DeploymentID       string
	ProcessPID         uint32
	CanExitMaintenance bool
	ReadyForHotReload  bool
	LastError          *string
	Pools              []PoolMaintenancePool
}

// PoolMaintenanceEnterRequest is the body of
// POST /rustfs/admin/v3/pools/maintenance/enter. RustFS 1.1.0 requires mode
// ("expand" or "decommission"); pool is carried for the provider's pool-scoped
// resource and is ignored by servers that model maintenance deployment-wide.
type PoolMaintenanceEnterRequest struct {
	Pool           string `json:"pool,omitempty"`
	Mode           string `json:"mode"`
	Reason         string `json:"reason,omitempty"`
	ConfigFilePath string `json:"configFilePath,omitempty"`
}

// PoolMaintenanceExitRequest is the body of
// POST /rustfs/admin/v3/pools/maintenance/exit. Omitted fields take the
// server defaults (apply=true).
type PoolMaintenanceExitRequest struct {
	Pool           string   `json:"pool,omitempty"`
	Apply          *bool    `json:"apply,omitempty"`
	Force          *bool    `json:"force,omitempty"`
	Mode           string   `json:"mode,omitempty"`
	Volumes        []string `json:"volumes,omitempty"`
	VolumesSpec    string   `json:"volumesSpec,omitempty"`
	ConfigFilePath string   `json:"configFilePath,omitempty"`
}

// PoolConfigCheckRequest is the candidate topology accepted by
// POST /rustfs/admin/v3/pools/config/check and
// POST /rustfs/admin/v3/pools/preflight.
type PoolConfigCheckRequest struct {
	Mode           string   `json:"mode,omitempty"`
	Volumes        []string `json:"volumes,omitempty"`
	VolumesSpec    string   `json:"volumesSpec,omitempty"`
	ConfigFilePath string   `json:"configFilePath,omitempty"`
}

// PoolReloadRequest is the body of POST /rustfs/admin/v3/pools/reload.
type PoolReloadRequest struct {
	Mode               string   `json:"mode,omitempty"`
	Volumes            []string `json:"volumes,omitempty"`
	VolumesSpec        string   `json:"volumesSpec,omitempty"`
	ConfigFilePath     string   `json:"configFilePath,omitempty"`
	RequireMaintenance *bool    `json:"requireMaintenance,omitempty"`
}

// PoolConfigCheckReport is the answer of
// POST /rustfs/admin/v3/pools/config/check. It is side-effect free.
type PoolConfigCheckReport struct {
	RawJSON string

	Valid              bool
	Verdict            string
	CanExitMaintenance bool
	CheckedAt          string
	Source             string
	ConfigFilePath     *string
	ConfigSha256       *string
	Mode               *string
	TransitionKind     string
	CandidateVolumes   []string
	Messages           []string
	Errors             []string
	Warnings           []string
	Summary            string
}

// PoolPreflightReport is the answer of POST /rustfs/admin/v3/pools/preflight.
type PoolPreflightReport struct {
	RawJSON string

	Ready              bool
	CanExitMaintenance bool
	ReadyForHotReload  bool
	CheckedAt          string
	MaintenanceActive  bool
	Summary            string
	Errors             []string
	Warnings           []string
	ConfigCheckValid   *bool
	ConfigCheck        *PoolConfigCheckReport
}

// PoolReloadResult is the answer of POST /rustfs/admin/v3/pools/reload and
// POST /rustfs/admin/v3/pools/maintenance/exit.
type PoolReloadResult struct {
	RawJSON string

	Reloaded                bool
	Aborted                 bool
	MaintenanceExited       bool
	ZeroDowntime            bool
	ConfigPersistedVerified bool
	ProcessPID              uint32
	PreviousGeneration      uint64
	NewGeneration           uint64
	PreviousPoolCount       int
	NewPoolCount            int
	TransitionKind          string
	ActiveVolumes           []string
	Message                 string
	CompletedAt             string
}

// --- small tolerant JSON helpers -------------------------------------------

func jsonLookup(object map[string]json.RawMessage, keys ...string) (json.RawMessage, bool) {
	for _, key := range keys {
		if raw, ok := object[key]; ok {
			return raw, true
		}
	}
	return nil, false
}

func decodeJSONObject(raw []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("empty JSON body")
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("expected JSON object, got %q", string(trimmed))
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, errors.New("expected JSON object, got null")
	}
	return object, nil
}

func rawString(object map[string]json.RawMessage, keys ...string) (string, bool) {
	raw, ok := jsonLookup(object, keys...)
	if !ok || len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func rawStringPtr(object map[string]json.RawMessage, keys ...string) *string {
	value, ok := rawString(object, keys...)
	if !ok {
		return nil
	}
	return &value
}

func rawBool(object map[string]json.RawMessage, keys ...string) (bool, bool) {
	raw, ok := jsonLookup(object, keys...)
	if !ok || len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return false, false
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, false
	}
	return value, true
}

func rawUint64(object map[string]json.RawMessage, keys ...string) uint64 {
	raw, ok := jsonLookup(object, keys...)
	if !ok || len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return 0
	}
	var value uint64
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0
	}
	return value
}

func rawInt(object map[string]json.RawMessage, keys ...string) int {
	raw, ok := jsonLookup(object, keys...)
	if !ok || len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return 0
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0
	}
	return value
}

func rawStringSlice(object map[string]json.RawMessage, keys ...string) []string {
	raw, ok := jsonLookup(object, keys...)
	if !ok || len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil
	}
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil
	}
	return values
}

// --- pool maintenance -------------------------------------------------------

// GetPoolMaintenanceStatus reads GET /rustfs/admin/v3/pools/maintenance/status.
func (c *RustfsAdmin) GetPoolMaintenanceStatus(ctx context.Context) (PoolMaintenanceStatus, error) {
	if err := c.CheckFeature(ctx, FeaturePoolMaintenanceStatus); err != nil {
		return PoolMaintenanceStatus{}, err
	}

	resp, err := c.doRequest(ctx, RequestData{
		Method:  http.MethodGet,
		RelPath: "pools/maintenance/status",
	})
	if err != nil {
		return PoolMaintenanceStatus{}, c.featureErrorPreservingCode(ctx, err, FeaturePoolMaintenanceStatus)
	}
	defer drainClose(resp)

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return PoolMaintenanceStatus{}, fmt.Errorf("read pool maintenance status: %w", err)
	}
	status, err := decodePoolMaintenanceStatus(raw)
	if err != nil {
		return PoolMaintenanceStatus{}, fmt.Errorf("decode pool maintenance status: %w", err)
	}
	return status, nil
}

func decodePoolMaintenanceStatus(raw []byte) (PoolMaintenanceStatus, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return PoolMaintenanceStatus{}, errors.New("empty response body")
	}

	status := PoolMaintenanceStatus{RawJSON: string(raw)}
	if trimmed[0] == '[' {
		pools, err := decodePoolList(trimmed, false)
		if err != nil {
			return PoolMaintenanceStatus{}, err
		}
		status.Pools = pools
		return status, nil
	}

	object, err := decodeJSONObject(trimmed)
	if err != nil {
		return PoolMaintenanceStatus{}, err
	}

	status.Epoch = rawUint64(object, "epoch")
	status.Active, _ = rawBool(object, "active", "maintenanceActive", "maintenance_active")
	status.Mode, _ = rawString(object, "mode")
	status.EnteredAt = rawStringPtr(object, "enteredAt", "entered_at")
	status.EnteredBy = rawStringPtr(object, "enteredBy", "entered_by")
	status.Reason = rawStringPtr(object, "reason")
	status.ConfigLocked, _ = rawBool(object, "configLocked", "config_locked")
	status.ConfigFilePath = rawStringPtr(object, "configFilePath", "config_file_path")
	status.ConfigFileChanged, _ = rawBool(object, "configFileChanged", "config_file_changed")
	status.LockedVolumes = rawStringSlice(object, "lockedVolumes", "locked_volumes")
	status.ActiveVolumes = rawStringSlice(object, "activeVolumes", "active_volumes")
	status.ActivePoolCount = rawInt(object, "activePoolCount", "active_pool_count")
	status.TopologyGeneration = rawUint64(object, "topologyGeneration", "topology_generation")
	status.DeploymentID, _ = rawString(object, "deploymentId", "deployment_id")
	status.ProcessPID = uint32(rawUint64(object, "processPid", "process_pid"))
	status.CanExitMaintenance, _ = rawBool(object, "canExitMaintenance", "can_exit_maintenance")
	status.ReadyForHotReload, _ = rawBool(object, "readyForHotReload", "ready_for_hot_reload")
	status.LastError = rawStringPtr(object, "lastError", "last_error")

	// An explicit per-pool list (the shape older probes may return) wins over
	// the deployment-wide active_pools geometry list.
	if raw, ok := jsonLookup(object, "pools", "maintenancePools", "maintenance_pools"); ok {
		if pools, err := decodePoolList(raw, status.Active); err == nil {
			status.Pools = pools
		}
	}
	if len(status.Pools) == 0 {
		if raw, ok := jsonLookup(object, "activePools", "active_pools"); ok {
			pools, err := decodePoolList(raw, status.Active)
			if err != nil {
				return PoolMaintenanceStatus{}, err
			}
			status.Pools = pools
		}
	}
	return status, nil
}

func decodePoolList(raw []byte, active bool) ([]PoolMaintenancePool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}

	var objects []map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &objects); err != nil {
		// Also accept an object keyed by pool name, used by some probe shapes:
		// {"pools":{"/data":{"state":"maintenance"}}}. Sort the keys so the
		// normalized pool list is deterministic.
		var keyed map[string]json.RawMessage
		if objectErr := json.Unmarshal(trimmed, &keyed); objectErr != nil {
			return nil, err
		}
		names := make([]string, 0, len(keyed))
		for name := range keyed {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			value := keyed[name]
			entry := map[string]json.RawMessage{"name": json.RawMessage(strconv.Quote(name))}
			var nested map[string]json.RawMessage
			if json.Unmarshal(value, &nested) == nil {
				for key, nestedValue := range nested {
					entry[key] = nestedValue
				}
			} else if state, ok := rawStringFromValue(value); ok {
				entry["state"] = json.RawMessage(strconv.Quote(state))
			}
			objects = append(objects, entry)
		}
	}

	pools := make([]PoolMaintenancePool, 0, len(objects))
	for _, object := range objects {
		name, _ := rawString(object, "name", "pool", "cmdLine", "cmdline", "id")
		state, ok := rawString(object, "state", "status")
		if !ok {
			if maintenance, ok := rawBool(object, "maintenance", "maintenanceActive", "maintenance_active"); ok {
				if maintenance {
					state = "maintenance"
				} else {
					state = "normal"
				}
			} else if active {
				state = "maintenance"
			} else {
				state = "normal"
			}
		}
		state = strings.ToLower(strings.TrimSpace(state))
		if state == "active" || state == "" {
			if active {
				state = "maintenance"
			} else {
				state = "normal"
			}
		}
		pools = append(pools, PoolMaintenancePool{Name: name, State: state})
	}
	return pools, nil
}

func rawStringFromValue(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "", false
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

// EnterPoolMaintenance posts POST /rustfs/admin/v3/pools/maintenance/enter and
// returns the maintenance status the server reports.
func (c *RustfsAdmin) EnterPoolMaintenance(ctx context.Context, request PoolMaintenanceEnterRequest) (PoolMaintenanceStatus, error) {
	if err := c.CheckFeature(ctx, FeaturePoolMaintenanceEnter); err != nil {
		return PoolMaintenanceStatus{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return PoolMaintenanceStatus{}, err
	}
	resp, err := c.doRequest(ctx, RequestData{
		Method:  http.MethodPost,
		RelPath: "pools/maintenance/enter",
		Content: body,
	})
	if err != nil {
		return PoolMaintenanceStatus{}, c.featureErrorPreservingCode(ctx, err, FeaturePoolMaintenanceEnter)
	}
	defer drainClose(resp)

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return PoolMaintenanceStatus{}, fmt.Errorf("read pool maintenance enter response: %w", err)
	}
	status, err := decodePoolMaintenanceStatus(raw)
	if err != nil {
		return PoolMaintenanceStatus{}, fmt.Errorf("decode pool maintenance enter response: %w", err)
	}
	return status, nil
}

// ExitPoolMaintenance posts POST /rustfs/admin/v3/pools/maintenance/exit.
func (c *RustfsAdmin) ExitPoolMaintenance(ctx context.Context, request PoolMaintenanceExitRequest) (PoolReloadResult, error) {
	if err := c.CheckFeature(ctx, FeaturePoolMaintenanceExit); err != nil {
		return PoolReloadResult{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return PoolReloadResult{}, err
	}
	resp, err := c.doRequest(ctx, RequestData{
		Method:  http.MethodPost,
		RelPath: "pools/maintenance/exit",
		Content: body,
	})
	if err != nil {
		return PoolReloadResult{}, c.featureErrorPreservingCode(ctx, err, FeaturePoolMaintenanceExit)
	}
	defer drainClose(resp)

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return PoolReloadResult{}, fmt.Errorf("read pool maintenance exit response: %w", err)
	}
	result, err := decodePoolReloadResult(raw)
	if err != nil {
		return PoolReloadResult{}, fmt.Errorf("decode pool maintenance exit response: %w", err)
	}
	return result, nil
}

// CheckPoolConfig posts a candidate configuration to
// POST /rustfs/admin/v3/pools/config/check. The route is side-effect free.
func (c *RustfsAdmin) CheckPoolConfig(ctx context.Context, request PoolConfigCheckRequest) (PoolConfigCheckReport, error) {
	if err := c.CheckFeature(ctx, FeaturePoolConfigCheck); err != nil {
		return PoolConfigCheckReport{}, err
	}
	body, err := marshalPoolRequest(request)
	if err != nil {
		return PoolConfigCheckReport{}, err
	}
	resp, err := c.doRequest(ctx, RequestData{
		Method:  http.MethodPost,
		RelPath: "pools/config/check",
		Content: body,
	})
	if err != nil {
		return PoolConfigCheckReport{}, c.featureErrorPreservingCode(ctx, err, FeaturePoolConfigCheck)
	}
	defer drainClose(resp)

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return PoolConfigCheckReport{}, fmt.Errorf("read pool config check response: %w", err)
	}
	report, err := decodePoolConfigCheckReport(raw)
	if err != nil {
		return PoolConfigCheckReport{}, fmt.Errorf("decode pool config check response: %w", err)
	}
	return report, nil
}

// PreflightPoolReload posts a candidate configuration to
// POST /rustfs/admin/v3/pools/preflight.
func (c *RustfsAdmin) PreflightPoolReload(ctx context.Context, request PoolConfigCheckRequest) (PoolPreflightReport, error) {
	if err := c.CheckFeature(ctx, FeaturePoolPreflight); err != nil {
		return PoolPreflightReport{}, err
	}
	body, err := marshalPoolRequest(request)
	if err != nil {
		return PoolPreflightReport{}, err
	}
	resp, err := c.doRequest(ctx, RequestData{
		Method:  http.MethodPost,
		RelPath: "pools/preflight",
		Content: body,
	})
	if err != nil {
		return PoolPreflightReport{}, c.featureErrorPreservingCode(ctx, err, FeaturePoolPreflight)
	}
	defer drainClose(resp)

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return PoolPreflightReport{}, fmt.Errorf("read pool preflight response: %w", err)
	}
	report, err := decodePoolPreflightReport(raw)
	if err != nil {
		return PoolPreflightReport{}, fmt.Errorf("decode pool preflight response: %w", err)
	}
	return report, nil
}

// ReloadPools posts POST /rustfs/admin/v3/pools/reload.
func (c *RustfsAdmin) ReloadPools(ctx context.Context, request PoolReloadRequest) (PoolReloadResult, error) {
	if err := c.CheckFeature(ctx, FeaturePoolsReload); err != nil {
		return PoolReloadResult{}, err
	}
	body, err := marshalPoolRequest(request)
	if err != nil {
		return PoolReloadResult{}, err
	}
	resp, err := c.doRequest(ctx, RequestData{
		Method:  http.MethodPost,
		RelPath: "pools/reload",
		Content: body,
	})
	if err != nil {
		return PoolReloadResult{}, c.featureErrorPreservingCode(ctx, err, FeaturePoolsReload)
	}
	defer drainClose(resp)

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return PoolReloadResult{}, fmt.Errorf("read pools reload response: %w", err)
	}
	result, err := decodePoolReloadResult(raw)
	if err != nil {
		return PoolReloadResult{}, fmt.Errorf("decode pools reload response: %w", err)
	}
	return result, nil
}

// marshalPoolRequest always sends a JSON object, never an empty body, for the
// optional-body pool routes.
func marshalPoolRequest(request any) ([]byte, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 || string(body) == "null" {
		return []byte("{}"), nil
	}
	return body, nil
}

func decodePoolConfigCheckReport(raw []byte) (PoolConfigCheckReport, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return PoolConfigCheckReport{}, errors.New("empty response body")
	}
	object, err := decodeJSONObject(trimmed)
	if err != nil {
		return PoolConfigCheckReport{}, err
	}
	report := PoolConfigCheckReport{RawJSON: string(raw)}
	valid, validPresent := rawBool(object, "valid")
	report.Valid = valid
	report.CanExitMaintenance, _ = rawBool(object, "canExitMaintenance", "can_exit_maintenance")
	report.CheckedAt, _ = rawString(object, "checkedAt", "checked_at")
	report.Source, _ = rawString(object, "source")
	report.ConfigFilePath = rawStringPtr(object, "configFilePath", "config_file_path")
	report.ConfigSha256 = rawStringPtr(object, "configSha256", "config_sha256")
	report.Mode = rawStringPtr(object, "mode")
	report.TransitionKind, _ = rawString(object, "transitionKind", "transition_kind")
	report.CandidateVolumes = rawStringSlice(object, "candidateVolumes", "candidate_volumes")
	report.Messages = rawStringSlice(object, "messages")
	report.Errors = rawStringSlice(object, "errors")
	report.Warnings = rawStringSlice(object, "warnings")
	report.Summary, _ = rawString(object, "summary")
	if verdict, ok := rawString(object, "verdict", "status"); ok {
		report.Verdict = verdict
		if !validPresent {
			switch strings.ToLower(strings.TrimSpace(verdict)) {
			case "valid", "pass", "passed", "ok", "success":
				report.Valid = true
			}
		}
	}
	if report.Verdict == "" && validPresent {
		if report.Valid {
			report.Verdict = "valid"
		} else {
			report.Verdict = "invalid"
		}
	}
	return report, nil
}

func decodePoolPreflightReport(raw []byte) (PoolPreflightReport, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return PoolPreflightReport{}, errors.New("empty response body")
	}
	object, err := decodeJSONObject(trimmed)
	if err != nil {
		return PoolPreflightReport{}, err
	}
	report := PoolPreflightReport{RawJSON: string(raw)}
	report.Ready, _ = rawBool(object, "ready")
	report.CanExitMaintenance, _ = rawBool(object, "canExitMaintenance", "can_exit_maintenance")
	report.ReadyForHotReload, _ = rawBool(object, "readyForHotReload", "ready_for_hot_reload")
	report.CheckedAt, _ = rawString(object, "checkedAt", "checked_at")
	report.MaintenanceActive, _ = rawBool(object, "maintenanceActive", "maintenance_active")
	report.Summary, _ = rawString(object, "summary")
	report.Errors = rawStringSlice(object, "errors")
	report.Warnings = rawStringSlice(object, "warnings")
	if rawCheck, ok := jsonLookup(object, "configCheck", "config_check"); ok && len(bytes.TrimSpace(rawCheck)) > 0 && string(bytes.TrimSpace(rawCheck)) != "null" {
		if check, err := decodePoolConfigCheckReport(rawCheck); err == nil {
			report.ConfigCheck = &check
			valid := check.Valid
			report.ConfigCheckValid = &valid
		}
	}
	return report, nil
}

func decodePoolReloadResult(raw []byte) (PoolReloadResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return PoolReloadResult{RawJSON: ""}, nil
	}
	object, err := decodeJSONObject(trimmed)
	if err != nil {
		return PoolReloadResult{}, err
	}
	result := PoolReloadResult{RawJSON: string(raw)}
	result.Reloaded, _ = rawBool(object, "reloaded")
	result.Aborted, _ = rawBool(object, "aborted")
	result.MaintenanceExited, _ = rawBool(object, "maintenanceExited", "maintenance_exited")
	result.ZeroDowntime, _ = rawBool(object, "zeroDowntime", "zero_downtime")
	result.ConfigPersistedVerified, _ = rawBool(object, "configPersistedVerified", "config_persisted_verified")
	result.ProcessPID = uint32(rawUint64(object, "processPid", "process_pid"))
	result.PreviousGeneration = rawUint64(object, "previousGeneration", "previous_generation")
	result.NewGeneration = rawUint64(object, "newGeneration", "new_generation")
	result.PreviousPoolCount = rawInt(object, "previousPoolCount", "previous_pool_count")
	result.NewPoolCount = rawInt(object, "newPoolCount", "new_pool_count")
	result.TransitionKind, _ = rawString(object, "transitionKind", "transition_kind")
	result.ActiveVolumes = rawStringSlice(object, "activeVolumes", "active_volumes")
	result.Message, _ = rawString(object, "message")
	result.CompletedAt, _ = rawString(object, "completedAt", "completed_at")
	return result, nil
}
