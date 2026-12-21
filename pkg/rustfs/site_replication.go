// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// SiteReplicationSite models a peer site as accepted by the
// site-replication/add and site-replication/edit admin endpoints. Wire field
// names follow the RustFS (MinIO-compatible) site-replication protocol.
type SiteReplicationSite struct {
	Name          string `json:"name"`
	Endpoint      string `json:"endpoints"`
	AccessKey     string `json:"accessKey,omitempty"`
	SecretKey     string `json:"secretKey,omitempty"`
	SkipTLSVerify bool   `json:"skipTlsVerify,omitempty"`
	CACertPEM     string `json:"caCertPem,omitempty"`
}

// SiteReplicationPeer is a peer site as reported by the site-replication/info
// endpoint.
type SiteReplicationPeer struct {
	Name          string `json:"name"`
	Endpoint      string `json:"endpoint"`
	DeploymentID  string `json:"deploymentID"`
	SkipTLSVerify bool   `json:"skipTlsVerify"`
}

// SiteReplicationInfo is the response of the site-replication/info endpoint.
type SiteReplicationInfo struct {
	Enabled bool                  `json:"enabled"`
	Name    string                `json:"name"`
	Sites   []SiteReplicationPeer `json:"sites"`
}

// SiteReplicationStatus is the response of the add/remove/edit endpoints.
type SiteReplicationStatus struct {
	Status      string `json:"status"`
	ErrorDetail string `json:"errorDetail"`
}

// SiteReplicationResync is the response of the site-replication/resync/op
// endpoint.
type SiteReplicationResync struct {
	OpType string `json:"op"`
	ID     string `json:"id"`
	Status string `json:"status"`
	State  string `json:"state"`
	// ErrDetail reports why an operation failed. It is empty on success and is
	// what the resync resource surfaces as `message`.
	ErrDetail string `json:"errorDetail,omitempty"`
}

func (c *RustfsAdmin) SiteReplicationAdd(ctx context.Context, site SiteReplicationSite) error {
	//#nosec G117 — AccessKey is a public identifier, not a secret
	body, err := json.Marshal([]SiteReplicationSite{site})
	if err != nil {
		return err
	}
	return c.siteReplicationWrite(ctx, "site-replication/add", body)
}

// SiteReplicationPeerEdit is the wire shape of the public site-replication/edit
// route. RustFS parses a single PeerInfo object there — unlike
// site-replication/add, which takes an array of SiteReplicationSite — and names
// the endpoint field "endpoint" (singular). Verified against RustFS 1.0.3: the
// array/plural shape the add route accepts is rejected by the edit route with
// "invalid JSON: invalid type: map, expected a string at line 1 column 1", and
// "endpoints" leaves the endpoint empty
// ("invalid site endpoint “: relative URL without a base").
//
// The route is the public edit: it updates the local topology and fans the
// change out to every peer. The similarly named site-replication/peer/edit is
// the peer-side delivery used by that fan-out and must not be called directly:
// it only rewrites the receiving site and leaves the rest of the group
// diverged.
type SiteReplicationPeerEdit struct {
	Name          string `json:"name"`
	Endpoint      string `json:"endpoint"`
	DeploymentID  string `json:"deploymentID,omitempty"`
	AccessKey     string `json:"accessKey,omitempty"`
	SecretKey     string `json:"secretKey,omitempty"`
	SkipTLSVerify bool   `json:"skipTlsVerify,omitempty"`
	CACertPEM     string `json:"caCertPem,omitempty"`
}

// EditPeer edits one peer across the site-replication group. Changing a peer's
// endpoint or TLS settings in place is what the existing rustfs_site_replication
// resource does on update, so Terraform does not have to destroy and recreate
// the group.
func (c *RustfsAdmin) EditPeer(ctx context.Context, peer SiteReplicationPeerEdit) error {
	//#nosec G117 — AccessKey is a public identifier, not a secret
	body, err := json.Marshal(peer)
	if err != nil {
		return err
	}
	return c.siteReplicationWrite(ctx, "site-replication/edit", body)
}

// FeatureSiteReplicationRemoveV2 is the RustFS 1.1.0 durable site-removal
// route (PUT /rustfs/admin/v3/site-replication/remove-v2) with dry-run and
// execute phases.
const FeatureSiteReplicationRemoveV2 Feature = "site replication remove-v2"

// FeatureSiteReplicationRemoveV2Capabilities is the RustFS 1.1.0 capability
// probe that advertises durable site removal
// (GET /rustfs/admin/v3/site-replication/remove-v2/capabilities).
const FeatureSiteReplicationRemoveV2Capabilities Feature = "site replication remove-v2 capabilities"

// SiteReplicationRemoveV2Capabilities is the subset of the remove-v2
// capability response the provider uses to decide between the durable v2 flow
// and the legacy remove route. RustFS 1.1.0 answers
// {"contractVersion":2,"durableCleanup":true}.
type SiteReplicationRemoveV2Capabilities struct {
	ContractVersion int  `json:"contractVersion"`
	DurableCleanup  bool `json:"durableCleanup"`
}

func (c SiteReplicationRemoveV2Capabilities) supportsRemoveV2() bool {
	return c.ContractVersion == 2 && c.DurableCleanup
}

// Modes accepted by the remove-v2 route. They follow the site-replication
// repair convention: a dry-run plans and returns a preflight token, and
// execute repeats the request with the same operation id, sites and token.
const (
	SiteReplicationRemoveV2DryRun  = "dry-run"
	SiteReplicationRemoveV2Execute = "execute"
)

// SiteReplicationRemoveV2Request is the body of site-replication/remove-v2.
// Field names follow the server's camelCase contract.
type SiteReplicationRemoveV2Request struct {
	Mode                string   `json:"mode"`
	Sites               []string `json:"sites,omitempty"`
	All                 bool     `json:"all,omitempty"`
	DecommissionedSites []string `json:"decommissionedSites,omitempty"`
	OperationID         string   `json:"operationId,omitempty"`
	PreflightToken      string   `json:"preflightToken,omitempty"`
}

// SiteReplicationRemoveV2Status is the response of both the dry-run and the
// execute phase of site-replication/remove-v2.
type SiteReplicationRemoveV2Status struct {
	ContractVersion             int      `json:"contractVersion"`
	OperationID                 string   `json:"operationId"`
	Status                      string   `json:"status"`
	PreflightToken              string   `json:"preflightToken"`
	RemovedDeploymentIDs        []string `json:"removedDeploymentIds"`
	DecommissionedDeploymentIDs []string `json:"decommissionedDeploymentIds"`
	PendingPeers                []string `json:"pendingPeers"`
	LocalCleanupComplete        bool     `json:"localCleanupComplete"`
	Errors                      []string `json:"errors"`
}

// RemovePeer removes peers from the site-replication group. The public remove
// route notifies every remaining peer; site-replication/peer/remove is the
// peer-side delivery used by that notification and is not a substitute.
//
// On RustFS 1.1.0 the provider uses the durable remove-v2 flow: probe
// capabilities, dry-run the requested site list, then execute with the same
// site list, operation id and preflight token. Servers that do not advertise
// remove-v2 (or answer the probe as an unimplemented/missing route) fall back
// to the legacy PUT site-replication/remove route with {"sites":[...]}. Once
// the capability is supported, a dry-run failure is returned without falling
// back to legacy or executing; a successful dry-run is never followed by a
// legacy fallback.
func (c *RustfsAdmin) RemovePeer(ctx context.Context, names []string) error {
	// Keep one immutable snapshot: dry-run and execute must carry the exact
	// same site list even if the caller mutates its slice in between.
	sites := make([]string, len(names))
	copy(sites, names)

	capabilities, err := c.siteReplicationRemoveV2Capabilities(ctx)
	if err != nil {
		if siteReplicationRemoveV2ProbeFallback(err) {
			return c.removePeerLegacy(ctx, sites)
		}
		return err
	}
	if !capabilities.supportsRemoveV2() {
		return c.removePeerLegacy(ctx, sites)
	}

	dryRun, err := c.siteReplicationRemoveV2(ctx, SiteReplicationRemoveV2Request{
		Mode:  SiteReplicationRemoveV2DryRun,
		Sites: sites,
	})
	if err != nil {
		return err
	}
	if err := siteReplicationRemoveV2DryRunError(dryRun); err != nil {
		return err
	}
	if dryRun.OperationID == "" || dryRun.PreflightToken == "" {
		return errors.New("site replication remove-v2 dry-run did not return an operationId and preflightToken")
	}

	result, err := c.siteReplicationRemoveV2(ctx, SiteReplicationRemoveV2Request{
		Mode:           SiteReplicationRemoveV2Execute,
		Sites:          sites,
		OperationID:    dryRun.OperationID,
		PreflightToken: dryRun.PreflightToken,
	})
	if err != nil {
		return err
	}
	if result.Status != "success" || len(result.Errors) > 0 {
		detail := strings.Join(result.Errors, "; ")
		if detail == "" {
			detail = "no error detail"
		}
		return fmt.Errorf("site replication remove-v2 did not complete: status %q: %s", result.Status, detail)
	}
	return nil
}

// siteReplicationRemoveV2Capabilities reads the remove-v2 capability probe. It
// deliberately does not call CheckFeature: older servers must fall back to the
// legacy route instead of failing before the probe.
func (c *RustfsAdmin) siteReplicationRemoveV2Capabilities(ctx context.Context) (SiteReplicationRemoveV2Capabilities, error) {
	resp, err := c.doRequest(ctx, RequestData{
		Method:  http.MethodGet,
		RelPath: "site-replication/remove-v2/capabilities",
	})
	if err != nil {
		return SiteReplicationRemoveV2Capabilities{}, err
	}
	defer drainClose(resp)

	var capabilities SiteReplicationRemoveV2Capabilities
	if err := json.NewDecoder(resp.Body).Decode(&capabilities); err != nil {
		return SiteReplicationRemoveV2Capabilities{}, fmt.Errorf("decode site replication remove-v2 capabilities: %w", err)
	}
	return capabilities, nil
}

// siteReplicationRemoveV2DryRunError reports a dry-run that did not produce a
// usable removal plan. The dry-run route answers 200 with a status document
// even when it cannot plan the removal, so its status and errors must be
// inspected before execute is sent.
func siteReplicationRemoveV2DryRunError(status SiteReplicationRemoveV2Status) error {
	if len(status.Errors) > 0 {
		return fmt.Errorf(
			"site replication remove-v2 dry-run failed: status %q: %s",
			status.Status, strings.Join(status.Errors, "; "),
		)
	}
	if strings.EqualFold(status.Status, "planned") || strings.EqualFold(status.Status, "success") {
		return nil
	}
	return fmt.Errorf(
		"site replication remove-v2 dry-run did not plan the removal: status %q",
		status.Status,
	)
}

func (c *RustfsAdmin) siteReplicationRemoveV2(ctx context.Context, request SiteReplicationRemoveV2Request) (SiteReplicationRemoveV2Status, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return SiteReplicationRemoveV2Status{}, err
	}
	resp, err := c.doRequest(ctx, RequestData{
		Method:  http.MethodPut,
		RelPath: "site-replication/remove-v2",
		Content: body,
	})
	if err != nil {
		return SiteReplicationRemoveV2Status{}, err
	}
	defer drainClose(resp)

	var status SiteReplicationRemoveV2Status
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return SiteReplicationRemoveV2Status{}, fmt.Errorf("decode site replication remove-v2 response: %w", err)
	}
	return status, nil
}

func (c *RustfsAdmin) removePeerLegacy(ctx context.Context, sites []string) error {
	body, err := json.Marshal(struct {
		Sites []string `json:"sites"`
	}{Sites: sites})
	if err != nil {
		return err
	}
	return c.siteReplicationWrite(ctx, "site-replication/remove", body)
}

// siteReplicationRemoveV2ProbeFallback reports whether the capability probe
// failed because the route is missing or explicitly unimplemented. Transport
// errors, authentication failures and unexpected server errors are surfaced
// instead of silently choosing the legacy route.
func siteReplicationRemoveV2ProbeFallback(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented, http.StatusUpgradeRequired:
		return true
	}
	return strings.EqualFold(apiErr.Code, "NotImplemented")
}

func (c *RustfsAdmin) SiteReplicationInfo(ctx context.Context) (SiteReplicationInfo, error) {
	reqData := RequestData{
		Method:  "GET",
		RelPath: "site-replication/info",
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return SiteReplicationInfo{}, err
	}
	defer drainClose(resp)
	var info SiteReplicationInfo
	err = json.NewDecoder(resp.Body).Decode(&info)
	return info, err
}

// SiteReplicationResyncOp triggers, cancels, or inspects a resync against a
// peer site. operation is one of "start", "cancel", or "status". The server
// identifies the target peer by deploymentID.
func (c *RustfsAdmin) SiteReplicationResyncOp(ctx context.Context, operation string, peer SiteReplicationPeer) (SiteReplicationResync, error) {
	body, err := json.Marshal(peer)
	if err != nil {
		return SiteReplicationResync{}, err
	}
	reqData := RequestData{
		Method:  "PUT",
		RelPath: "site-replication/resync/op",
		QueryValues: map[string][]string{
			"operation": {operation},
		},
		Content: body,
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return SiteReplicationResync{}, c.featureError(ctx, err, FeatureSiteReplicationResync)
	}
	defer drainClose(resp)
	var resync SiteReplicationResync
	err = json.NewDecoder(resp.Body).Decode(&resync)
	return resync, err
}

// Deliberately not surfaced by this client:
//
//   - site-replication/peer/edit, peer/remove and peer/edit-capabilities are
//     the peer-side half of a fan-out. The public routes above (edit, remove)
//     call them on every peer; calling them directly would change one site and
//     leave the rest diverged. edit-capabilities is the capability probe that
//     edit performs before changing endpoint targets or TLS settings.
//   - site-replication/devnull, netperf and rotate-svc-acct are diagnostics or
//     one-off recovery commands. They have no declarative end state, so they do
//     not belong in a Terraform resource.
//   - site-replication/peer/bucket-ops, peer/iam-item, peer/bucket-meta,
//     peer/join and state/edit are the internal peer replication protocol, and
//     peer/idp-settings is the IDP probe the add preflight makes. None of them
//     is an operator command.
//
// The routes below are the operator-facing remainder.

// Site-replication repair modes accepted by site-replication/repair. Dry-run
// returns a preflight plan and a token; execute requires that token.
const (
	SiteReplicationRepairDryRun  = "dry-run"
	SiteReplicationRepairExecute = "execute"
)

// SiteReplicationRepairRequest is the body of site-replication/repair.
type SiteReplicationRepairRequest struct {
	Mode           string `json:"mode"`
	PreflightToken string `json:"preflightToken,omitempty"`
	OperationID    string `json:"operationId,omitempty"`
}

// SiteReplicationRepairPreflight is the response of a dry-run. The token names
// the plan the server computed and is what an execute request must carry.
type SiteReplicationRepairPreflight struct {
	Mode           string                               `json:"mode"`
	Status         string                               `json:"status"`
	PreflightToken string                               `json:"preflightToken"`
	RetryEvents    int64                                `json:"retryEvents"`
	Sites          map[string]SiteReplicationRepairSite `json:"sites"`
}

// SiteReplicationRepairOperation is the response of an execute and of
// site-replication/repair/status. Execute runs synchronously and returns the
// terminal or partial operation; status re-reads a persisted operation.
type SiteReplicationRepairOperation struct {
	Mode        string                               `json:"mode"`
	OperationID string                               `json:"operationId"`
	Status      string                               `json:"status"`
	Sites       map[string]SiteReplicationRepairSite `json:"sites"`
	CreatedAt   string                               `json:"createdAt,omitempty"`
	UpdatedAt   string                               `json:"updatedAt,omitempty"`
	CompletedAt string                               `json:"completedAt,omitempty"`
}

// SiteReplicationRepairSite is one site's repair progress. Families groups the
// tasks by the subsystem they reconcile; RustFS currently reports the
// "replication" family.
type SiteReplicationRepairSite struct {
	DeploymentID string                                 `json:"deploymentId"`
	Name         string                                 `json:"name"`
	Families     map[string]SiteReplicationRepairFamily `json:"families"`
}

// SiteReplicationRepairFamily is the progress of one repair family on one site.
type SiteReplicationRepairFamily struct {
	Planned     int64                       `json:"planned"`
	Succeeded   int64                       `json:"succeeded"`
	Failed      int64                       `json:"failed"`
	RetryEvents int64                       `json:"retryEvents"`
	Tasks       []SiteReplicationRepairTask `json:"tasks"`
	Errors      []string                    `json:"errors"`
}

// SiteReplicationRepairTask is one reconciled item within a repair family.
type SiteReplicationRepairTask struct {
	TaskID string `json:"taskId"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// SiteReplicationRepairPreflight asks the server to plan a repair without
// changing anything and returns the token an execute must present.
func (c *RustfsAdmin) SiteReplicationRepairPreflight(ctx context.Context) (SiteReplicationRepairPreflight, error) {
	body, err := json.Marshal(SiteReplicationRepairRequest{Mode: SiteReplicationRepairDryRun})
	if err != nil {
		return SiteReplicationRepairPreflight{}, err
	}
	reqData := RequestData{
		Method:  "PUT",
		RelPath: "site-replication/repair",
		Content: body,
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return SiteReplicationRepairPreflight{}, err
	}
	defer drainClose(resp)
	var preflight SiteReplicationRepairPreflight
	err = json.NewDecoder(resp.Body).Decode(&preflight)
	return preflight, err
}

// SiteReplicationRepairExecute runs a planned repair. It is synchronous: the
// returned operation is already terminal unless the server failed mid-flight.
// Re-sending the same operation id and token is safe; RustFS retires the token
// once the operation succeeds.
func (c *RustfsAdmin) SiteReplicationRepairExecute(ctx context.Context, preflightToken, operationID string) (SiteReplicationRepairOperation, error) {
	body, err := json.Marshal(SiteReplicationRepairRequest{
		Mode:           SiteReplicationRepairExecute,
		PreflightToken: preflightToken,
		OperationID:    operationID,
	})
	if err != nil {
		return SiteReplicationRepairOperation{}, err
	}
	reqData := RequestData{
		Method:  "PUT",
		RelPath: "site-replication/repair",
		Content: body,
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return SiteReplicationRepairOperation{}, err
	}
	defer drainClose(resp)
	var operation SiteReplicationRepairOperation
	err = json.NewDecoder(resp.Body).Decode(&operation)
	return operation, err
}

// SiteReplicationRepairStatus re-reads a persisted repair operation. RustFS
// keeps a bounded history and prunes the oldest successful operations, so a
// missing operation is not unusual for an old id; the error names it
// explicitly ("repair operation was not found") so callers can tell it apart
// from a genuine failure.
func (c *RustfsAdmin) SiteReplicationRepairStatus(ctx context.Context, operationID string) (SiteReplicationRepairOperation, error) {
	reqData := RequestData{
		Method:  "GET",
		RelPath: "site-replication/repair/status",
		QueryValues: map[string][]string{
			"operation-id": {operationID},
		},
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return SiteReplicationRepairOperation{}, err
	}
	defer drainClose(resp)
	var operation SiteReplicationRepairOperation
	err = json.NewDecoder(resp.Body).Decode(&operation)
	return operation, err
}

func (c *RustfsAdmin) siteReplicationWrite(ctx context.Context, relPath string, body []byte) error {
	reqData := RequestData{
		Method:  "PUT",
		RelPath: relPath,
		Content: body,
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return err
	}
	defer drainClose(resp)
	return nil
}

// FeatureSiteReplicationStatus is the site-replication status read by the
// rustfs_site_replication_status data source
// (GET /rustfs/admin/v3/site-replication/status).
const FeatureSiteReplicationStatus Feature = "site replication status"

// FeatureSiteReplicationMetaInfo is the site-replication metainfo read
// (GET /rustfs/admin/v3/site-replication/metainfo).
const FeatureSiteReplicationMetaInfo Feature = "site replication metainfo"

// FeatureSiteReplicationResync is the operator-driven resync
// (PUT /rustfs/admin/v3/site-replication/resync/op).
const FeatureSiteReplicationResync Feature = "site replication resync"

func init() {
	// The routes are registered and implemented in the tagged RustFS source for
	// 1.0.1 through 1.0.3, so there is no version floor to advertise.
	registerFeature(FeatureSiteReplicationStatus, featureSpec{
		route: "GET /rustfs/admin/v3/site-replication/status",
	})
	registerFeature(FeatureSiteReplicationMetaInfo, featureSpec{
		route: "GET /rustfs/admin/v3/site-replication/metainfo",
	})
	registerFeature(FeatureSiteReplicationResync, featureSpec{
		route: "PUT /rustfs/admin/v3/site-replication/resync/op",
	})
	minRemoveV2 := &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"}
	registerFeature(FeatureSiteReplicationRemoveV2, featureSpec{
		route:      "PUT /rustfs/admin/v3/site-replication/remove-v2",
		minVersion: minRemoveV2,
	})
	registerFeature(FeatureSiteReplicationRemoveV2Capabilities, featureSpec{
		route:      "GET /rustfs/admin/v3/site-replication/remove-v2/capabilities",
		minVersion: minRemoveV2,
	})
}

// SiteReplicationPeerStatus is one site as the status route reports it. The
// status map is keyed by deployment ID; Name repeats the site name the
// site-replication/info route uses.
type SiteReplicationPeerStatus struct {
	Name               string `json:"name"`
	Endpoint           string `json:"endpoint"`
	DeploymentID       string `json:"deploymentID"`
	SyncState          string `json:"sync"`
	SkipTLSVerify      bool   `json:"skipTlsVerify"`
	ReplicateILMExpiry bool   `json:"replicate-ilm-expiry"`
}

// SiteReplicationSiteSummary is the replicated and total counters the server
// computes per site for one status read (SRSiteSummary on the wire).
type SiteReplicationSiteSummary struct {
	ReplicatedBuckets             int64 `json:"ReplicatedBuckets"`
	ReplicatedTags                int64 `json:"ReplicatedTags"`
	ReplicatedBucketPolicies      int64 `json:"ReplicatedBucketPolicies"`
	ReplicatedIAMPolicies         int64 `json:"ReplicatedIAMPolicies"`
	ReplicatedUsers               int64 `json:"ReplicatedUsers"`
	ReplicatedGroups              int64 `json:"ReplicatedGroups"`
	ReplicatedLockConfig          int64 `json:"ReplicatedLockConfig"`
	ReplicatedSSEConfig           int64 `json:"ReplicatedSSEConfig"`
	ReplicatedVersioningConfig    int64 `json:"ReplicatedVersioningConfig"`
	ReplicatedQuotaConfig         int64 `json:"ReplicatedQuotaConfig"`
	ReplicatedUserPolicyMappings  int64 `json:"ReplicatedUserPolicyMappings"`
	ReplicatedGroupPolicyMappings int64 `json:"ReplicatedGroupPolicyMappings"`
	ReplicatedILMExpiryRules      int64 `json:"ReplicatedILMExpiryRules"`
	ReplicatedCorsConfig          int64 `json:"ReplicatedCorsConfig"`
	TotalBucketsCount             int64 `json:"TotalBucketsCount"`
	TotalTagsCount                int64 `json:"TotalTagsCount"`
	TotalBucketPoliciesCount      int64 `json:"TotalBucketPoliciesCount"`
	TotalIAMPoliciesCount         int64 `json:"TotalIAMPoliciesCount"`
	TotalLockConfigCount          int64 `json:"TotalLockConfigCount"`
	TotalSSEConfigCount           int64 `json:"TotalSSEConfigCount"`
	TotalVersioningConfigCount    int64 `json:"TotalVersioningConfigCount"`
	TotalQuotaConfigCount         int64 `json:"TotalQuotaConfigCount"`
	TotalUsersCount               int64 `json:"TotalUsersCount"`
	TotalGroupsCount              int64 `json:"TotalGroupsCount"`
	TotalUserPolicyMappingCount   int64 `json:"TotalUserPolicyMappingCount"`
	TotalGroupPolicyMappingCount  int64 `json:"TotalGroupPolicyMappingCount"`
	TotalILMExpiryRulesCount      int64 `json:"TotalILMExpiryRulesCount"`
	TotalCorsConfigCount          int64 `json:"TotalCorsConfigCount"`
}

// SiteReplicationPeerError is a peer the status read could not reach, or whose
// site-replication state could not be read.
type SiteReplicationPeerError struct {
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Error    string `json:"error"`
}

// SiteReplicationRetryStats is the server's outstanding peer-delivery queue.
type SiteReplicationRetryStats struct {
	Pending   int64  `json:"pending"`
	Failed    int64  `json:"failed"`
	LastError string `json:"lastError"`
}

// SiteReplicationStatusInfo is the response of site-replication/status. Its
// maps are keyed by deployment ID; the provider sorts them by site name before
// writing state.
type SiteReplicationStatusInfo struct {
	Enabled           bool                                  `json:"enabled"`
	MaxBuckets        int64                                 `json:"MaxBuckets"`
	MaxUsers          int64                                 `json:"MaxUsers"`
	MaxGroups         int64                                 `json:"MaxGroups"`
	MaxPolicies       int64                                 `json:"MaxPolicies"`
	MaxILMExpiryRules int64                                 `json:"MaxILMExpiryRules"`
	Sites             map[string]SiteReplicationPeerStatus  `json:"Sites"`
	StatsSummary      map[string]SiteReplicationSiteSummary `json:"StatsSummary"`
	PeerErrors        map[string]SiteReplicationPeerError   `json:"PeerErrors"`
	RetryStats        *SiteReplicationRetryStats            `json:"RetryStats,omitempty"`
	APIVersion        string                                `json:"apiVersion"`
}

// SiteReplicationMetaInfo is the shape the provider reports for the metainfo
// route: the topology and the size of each replicated family, without the
// payload itself. The route returns every bucket, policy, IAM user and group
// document; retaining them in state would be enormous and version-dependent.
type SiteReplicationMetaInfo struct {
	Enabled                bool
	Name                   string
	DeploymentID           string
	APIVersion             string
	StateName              string
	StateUpdatedAt         string
	PeerCount              int64
	BucketCount            int64
	PolicyCount            int64
	UserCount              int64
	GroupCount             int64
	UserPolicyCount        int64
	GroupPolicyCount       int64
	ILMExpiryRuleCount     int64
	ReplicationConfigCount int64
}

// SiteReplicationStatus reads GET /v3/site-replication/status.
func (c *RustfsAdmin) SiteReplicationStatus(ctx context.Context) (SiteReplicationStatusInfo, error) {
	reqData := RequestData{
		Method:  "GET",
		RelPath: "site-replication/status",
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return SiteReplicationStatusInfo{}, c.featureError(ctx, err, FeatureSiteReplicationStatus)
	}
	defer drainClose(resp)
	var info SiteReplicationStatusInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return SiteReplicationStatusInfo{}, fmt.Errorf("decode site replication status: %w", err)
	}
	return info, nil
}

// SiteReplicationMetaInfo reads GET /v3/site-replication/metainfo and reports
// only the counts. The full payload is decoded into raw messages and dropped.
func (c *RustfsAdmin) SiteReplicationMetaInfo(ctx context.Context) (SiteReplicationMetaInfo, error) {
	reqData := RequestData{
		Method:  "GET",
		RelPath: "site-replication/metainfo",
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return SiteReplicationMetaInfo{}, c.featureError(ctx, err, FeatureSiteReplicationMetaInfo)
	}
	defer drainClose(resp)

	var wire struct {
		Enabled        bool                       `json:"enabled"`
		Name           string                     `json:"name"`
		DeploymentID   string                     `json:"deploymentID"`
		APIVersion     string                     `json:"apiVersion"`
		Buckets        map[string]json.RawMessage `json:"buckets"`
		Policies       map[string]json.RawMessage `json:"policies"`
		UserPolicies   map[string]json.RawMessage `json:"userPolicies"`
		UserInfoMap    map[string]json.RawMessage `json:"userInfoMap"`
		GroupDescMap   map[string]json.RawMessage `json:"groupDescMap"`
		GroupPolicies  map[string]json.RawMessage `json:"groupPolicies"`
		ReplicationCfg map[string]json.RawMessage `json:"replicationCfg"`
		ILMExpiryRules json.RawMessage            `json:"ilmExpiryRules"`
		State          struct {
			Name      string                     `json:"name"`
			Peers     map[string]json.RawMessage `json:"peers"`
			UpdatedAt string                     `json:"updatedAt"`
		} `json:"state"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wire); err != nil {
		return SiteReplicationMetaInfo{}, fmt.Errorf("decode site replication metainfo: %w", err)
	}

	return SiteReplicationMetaInfo{
		Enabled:                wire.Enabled,
		Name:                   wire.Name,
		DeploymentID:           wire.DeploymentID,
		APIVersion:             wire.APIVersion,
		StateName:              wire.State.Name,
		StateUpdatedAt:         wire.State.UpdatedAt,
		PeerCount:              int64(len(wire.State.Peers)),
		BucketCount:            int64(len(wire.Buckets)),
		PolicyCount:            int64(len(wire.Policies)),
		UserCount:              int64(len(wire.UserInfoMap)),
		GroupCount:             int64(len(wire.GroupDescMap)),
		UserPolicyCount:        int64(len(wire.UserPolicies)),
		GroupPolicyCount:       int64(len(wire.GroupPolicies)),
		ILMExpiryRuleCount:     int64(jsonCollectionLen(wire.ILMExpiryRules)),
		ReplicationConfigCount: int64(len(wire.ReplicationCfg)),
	}, nil
}

// jsonCollectionLen counts the entries of a JSON object or array. RustFS
// serialises ilmExpiryRules as a map keyed by rule name while MinIO's
// madmin-go serialises it as an array, so accepting both keeps the count right
// against either server.
func jsonCollectionLen(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err == nil {
		return len(object)
	}
	var array []json.RawMessage
	if err := json.Unmarshal(raw, &array); err == nil {
		return len(array)
	}
	return 0
}
