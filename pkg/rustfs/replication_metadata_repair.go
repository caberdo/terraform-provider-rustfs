// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

const (
	// FeatureReplicationLegacyMetadataPreview is the read-only legacy replica
	// metadata preview (GET /rustfs/admin/v3/replication/legacy-metadata).
	// RustFS 1.1.0 added the route; the caller needs the replication
	// diagnostic permission for the requested object.
	FeatureReplicationLegacyMetadataPreview Feature = "replication legacy metadata preview"

	// FeatureReplicationLegacyMetadataRepair applies the legacy replica
	// metadata repair (POST /rustfs/admin/v3/replication/legacy-metadata).
	// The caller needs admin:RepairReplicationMetadata.
	FeatureReplicationLegacyMetadataRepair Feature = "replication legacy metadata repair"

	// FeatureReplicationReplicaTagsRepair applies a signed replica tag repair
	// (POST /rustfs/admin/v3/replication/replica-tags/{bucket}).
	FeatureReplicationReplicaTagsRepair Feature = "replication replica tag repair"

	// FeatureReplicationReplicaMetadataRepair applies a signed audited replica
	// metadata repair (POST /rustfs/admin/v3/replication/replica-metadata/{bucket}).
	FeatureReplicationReplicaMetadataRepair Feature = "replication replica metadata repair"
)

func init() {
	minReplicationRepair := &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"}
	registerFeature(FeatureReplicationLegacyMetadataPreview, featureSpec{
		route:      "GET /rustfs/admin/v3/replication/legacy-metadata",
		minVersion: minReplicationRepair,
	})
	registerFeature(FeatureReplicationLegacyMetadataRepair, featureSpec{
		route:      "POST /rustfs/admin/v3/replication/legacy-metadata",
		minVersion: minReplicationRepair,
	})
	registerFeature(FeatureReplicationReplicaTagsRepair, featureSpec{
		route:      "POST /rustfs/admin/v3/replication/replica-tags/{bucket}",
		minVersion: minReplicationRepair,
	})
	registerFeature(FeatureReplicationReplicaMetadataRepair, featureSpec{
		route:      "POST /rustfs/admin/v3/replication/replica-metadata/{bucket}",
		minVersion: minReplicationRepair,
	})
}

// ReplicationMetadataRepairRequest carries the optional request facts the
// provider forwards to a replication metadata repair route. Only fields the
// caller set are encoded, so an operator can rely on the server's own defaults
// instead of receiving a value the probe has not confirmed. The provider never
// fabricates signatures or evidence; evidence-based routes require server
// facts the current schema does not model yet.
type ReplicationMetadataRepairRequest struct {
	DryRun *bool  `json:"dry_run,omitempty"`
	Prefix string `json:"prefix,omitempty"`
}

// ReplicationMetadataRepairResult is the server's answer to a replication
// metadata repair route. RustFS 1.1.0 returns a JSON document for the legacy
// route and an empty 200 with an x-amz-version-id header for the signed
// replica routes; JobID/Status/Outcome stay empty when the server did not
// report one and RawJSON keeps the unmodified body.
type ReplicationMetadataRepairResult struct {
	JobID     string `json:"job_id,omitempty"`
	Status    string `json:"status,omitempty"`
	Outcome   string `json:"outcome,omitempty"`
	RawJSON   string `json:"-"`
	VersionID string `json:"-"`
}

// UnmarshalJSON decodes the result document, folding camelCase and snake_case
// spellings of the job id and result fields into the typed attributes. Unknown
// fields are ignored and RawJSON on the parent preserves them.
func (r *ReplicationMetadataRepairResult) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	r.JobID = firstJSONString(fields, "job_id", "jobId", "operation_id", "operationId")
	r.Status = firstJSONString(fields, "status", "state")
	r.Outcome = firstJSONString(fields, "outcome", "result")
	return nil
}

// GetLegacyReplicationMetadata previews the legacy replica metadata repair
// (GET /rustfs/admin/v3/replication/legacy-metadata). It is used for
// diagnostics and probe checks; the route is read-only and remains internal
// until its evidence shape is modelled.
func (c *RustfsAdmin) GetLegacyReplicationMetadata(ctx context.Context) (ReplicationMetadataRepairResult, error) {
	if err := c.CheckFeature(ctx, FeatureReplicationLegacyMetadataPreview); err != nil {
		return ReplicationMetadataRepairResult{}, err
	}
	reqData := RequestData{
		Method:  http.MethodGet,
		RelPath: "replication/legacy-metadata",
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return ReplicationMetadataRepairResult{}, c.featureErrorPreservingCode(ctx, err, FeatureReplicationLegacyMetadataPreview)
	}
	defer drainClose(resp)
	return readReplicationRepairResult(resp)
}

// RepairLegacyReplicationMetadata applies the legacy replica metadata repair
// (POST /rustfs/admin/v3/replication/legacy-metadata).
func (c *RustfsAdmin) RepairLegacyReplicationMetadata(ctx context.Context, input ReplicationMetadataRepairRequest) (ReplicationMetadataRepairResult, error) {
	return c.replicationRepairPost(ctx, "replication/legacy-metadata", input, FeatureReplicationLegacyMetadataRepair)
}

// RepairReplicaTags applies a signed replica tag repair for bucket
// (POST /rustfs/admin/v3/replication/replica-tags/{bucket}).
func (c *RustfsAdmin) RepairReplicaTags(ctx context.Context, bucket string, input ReplicationMetadataRepairRequest) (ReplicationMetadataRepairResult, error) {
	relPath := "replication/replica-tags/" + url.PathEscape(bucket)
	return c.replicationRepairPost(ctx, relPath, input, FeatureReplicationReplicaTagsRepair)
}

// RepairReplicaMetadata applies a signed audited replica metadata repair for
// bucket (POST /rustfs/admin/v3/replication/replica-metadata/{bucket}).
func (c *RustfsAdmin) RepairReplicaMetadata(ctx context.Context, bucket string, input ReplicationMetadataRepairRequest) (ReplicationMetadataRepairResult, error) {
	relPath := "replication/replica-metadata/" + url.PathEscape(bucket)
	return c.replicationRepairPost(ctx, relPath, input, FeatureReplicationReplicaMetadataRepair)
}

func (c *RustfsAdmin) replicationRepairPost(ctx context.Context, relPath string, input ReplicationMetadataRepairRequest, feature Feature) (ReplicationMetadataRepairResult, error) {
	if err := c.CheckFeature(ctx, feature); err != nil {
		return ReplicationMetadataRepairResult{}, err
	}

	body, err := json.Marshal(input)
	if err != nil {
		return ReplicationMetadataRepairResult{}, err
	}
	reqData := RequestData{
		Method:  http.MethodPost,
		RelPath: relPath,
		Content: body,
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return ReplicationMetadataRepairResult{}, c.featureErrorPreservingCode(ctx, err, feature)
	}
	defer drainClose(resp)
	return readReplicationRepairResult(resp)
}

func readReplicationRepairResult(resp *http.Response) (ReplicationMetadataRepairResult, error) {
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return ReplicationMetadataRepairResult{}, err
	}

	result := ReplicationMetadataRepairResult{
		RawJSON:   string(data),
		VersionID: resp.Header.Get("X-Amz-Version-Id"),
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return result, nil
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return ReplicationMetadataRepairResult{}, fmt.Errorf("decode replication metadata repair result: %w", err)
	}
	result.RawJSON = string(data)
	result.VersionID = resp.Header.Get("X-Amz-Version-Id")
	return result, nil
}
