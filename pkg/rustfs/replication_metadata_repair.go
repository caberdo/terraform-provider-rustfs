// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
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

	// ReplicationEvidenceSHA256Header is the header RustFS 1.1.0 requires on a
	// repair request that carries a body. It must be covered by the SigV4
	// SignedHeaders and equal the lowercase hex SHA-256 of the exact body.
	//
	// The route contract, legacy query fields, evidence JSON shapes and this
	// digest header name were derived from upstream rustfs/rustfs tag 1.1.0
	// admin handlers; they still need live 1.1.0 probe confirmation before
	// being treated as frozen.
	ReplicationEvidenceSHA256Header = "x-rustfs-replication-evidence-sha256"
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

// ReplicationMetadataRepairRequest carries the operator-supplied request facts
// for a replication metadata repair.
//
// Bucket, Key, ARN and VersionID form the query of the legacy-metadata routes:
// RustFS 1.1.0 requires all four there (the object query parameter is spelled
// `versionId` on the wire). The signed routes take only the bucket in the path.
// Body is the operator's JSON evidence/repair document forwarded byte-for-byte;
// the client computes the evidence digest header from the exact bytes sent and
// the SigV4 signer covers that header. The provider never fabricates evidence.
type ReplicationMetadataRepairRequest struct {
	Bucket    string
	Key       string
	ARN       string
	VersionID string
	Body      []byte
}

// ReplicationMetadataRepairResult is the server's answer to a replication
// metadata repair route. RustFS 1.1.0 returns a report document for the legacy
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

// LegacyReplicaMetadataQuery converts the legacy query fields into the exact
// wire query RustFS expects. An error names the missing query field.
func LegacyReplicaMetadataQuery(input ReplicationMetadataRepairRequest) (url.Values, error) {
	missing := make([]string, 0, 4)
	for _, field := range []struct {
		name  string
		value string
	}{
		{"bucket", input.Bucket},
		{"key", input.Key},
		{"arn", input.ARN},
		{"versionId", input.VersionID},
	} {
		if strings.TrimSpace(field.value) == "" {
			missing = append(missing, field.name)
		}
	}
	if len(missing) > 0 {
		return nil, errors.New("legacy metadata repair requires query fields: " + strings.Join(missing, ", "))
	}
	return url.Values{
		"bucket":    []string{input.Bucket},
		"key":       []string{input.Key},
		"arn":       []string{input.ARN},
		"versionId": []string{input.VersionID},
	}, nil
}

// replicationEvidenceHeaders returns the headers a signed repair body needs:
// Content-Type plus the body SHA-256 digest header RustFS requires to match the
// SigV4 SignedHeaders. No headers are added for an empty body.
func replicationEvidenceHeaders(body []byte) http.Header {
	if len(body) == 0 {
		return nil
	}
	sum := sha256.Sum256(body)
	headers := http.Header{}
	headers.Set("Content-Type", "application/json")
	headers.Set(ReplicationEvidenceSHA256Header, hex.EncodeToString(sum[:]))
	return headers
}

// GetLegacyReplicationMetadata previews the legacy replica metadata repair
// (GET /rustfs/admin/v3/replication/legacy-metadata). RustFS requires bucket,
// key, arn and versionId query values; the route is read-only and remains
// internal until its report is modelled by a data source.
func (c *RustfsAdmin) GetLegacyReplicationMetadata(ctx context.Context, query ReplicationMetadataRepairRequest) (ReplicationMetadataRepairResult, error) {
	values, err := LegacyReplicaMetadataQuery(query)
	if err != nil {
		return ReplicationMetadataRepairResult{}, err
	}
	if err := c.CheckFeature(ctx, FeatureReplicationLegacyMetadataPreview); err != nil {
		return ReplicationMetadataRepairResult{}, err
	}
	reqData := RequestData{
		Method:      http.MethodGet,
		RelPath:     "replication/legacy-metadata",
		QueryValues: values,
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return ReplicationMetadataRepairResult{}, c.featureErrorPreservingCode(ctx, err, FeatureReplicationLegacyMetadataPreview)
	}
	defer drainClose(resp)
	return readReplicationRepairResult(resp)
}

// RepairLegacyReplicationMetadata applies the legacy replica metadata repair
// (POST /rustfs/admin/v3/replication/legacy-metadata). The query fields are
// required. When Body is set it is forwarded verbatim as the operator-supplied
// evidence document with the signed digest header; an empty Body sends no body,
// which RustFS treats as the legacy repair without audited evidence.
func (c *RustfsAdmin) RepairLegacyReplicationMetadata(ctx context.Context, input ReplicationMetadataRepairRequest) (ReplicationMetadataRepairResult, error) {
	values, err := LegacyReplicaMetadataQuery(input)
	if err != nil {
		return ReplicationMetadataRepairResult{}, err
	}
	if err := c.CheckFeature(ctx, FeatureReplicationLegacyMetadataRepair); err != nil {
		return ReplicationMetadataRepairResult{}, err
	}
	reqData := RequestData{
		Method:        http.MethodPost,
		RelPath:       "replication/legacy-metadata",
		QueryValues:   values,
		Content:       input.Body,
		CustomHeaders: replicationEvidenceHeaders(input.Body),
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return ReplicationMetadataRepairResult{}, c.featureErrorPreservingCode(ctx, err, FeatureReplicationLegacyMetadataRepair)
	}
	defer drainClose(resp)
	return readReplicationRepairResult(resp)
}

// RepairReplicaTags applies a signed replica tag repair for bucket
// (POST /rustfs/admin/v3/replication/replica-tags/{bucket}). The body must be
// the operator's ReplicaTagRepairRequest JSON document; the client computes and
// signs the evidence digest header without altering the bytes.
func (c *RustfsAdmin) RepairReplicaTags(ctx context.Context, bucket string, input ReplicationMetadataRepairRequest) (ReplicationMetadataRepairResult, error) {
	if strings.TrimSpace(bucket) == "" {
		return ReplicationMetadataRepairResult{}, errors.New("replica tag repair requires a bucket")
	}
	if len(input.Body) == 0 {
		return ReplicationMetadataRepairResult{}, errors.New("replica tag repair requires an operator-supplied JSON evidence body")
	}
	relPath := "replication/replica-tags/" + url.PathEscape(bucket)
	return c.replicationRepairPost(ctx, relPath, input.Body, FeatureReplicationReplicaTagsRepair)
}

// RepairReplicaMetadata applies a signed audited replica metadata repair for
// bucket (POST /rustfs/admin/v3/replication/replica-metadata/{bucket}). The
// body must be the operator's LegacyReplicaRepairEvidence JSON document.
func (c *RustfsAdmin) RepairReplicaMetadata(ctx context.Context, bucket string, input ReplicationMetadataRepairRequest) (ReplicationMetadataRepairResult, error) {
	if strings.TrimSpace(bucket) == "" {
		return ReplicationMetadataRepairResult{}, errors.New("replica metadata repair requires a bucket")
	}
	if len(input.Body) == 0 {
		return ReplicationMetadataRepairResult{}, errors.New("replica metadata repair requires an operator-supplied JSON evidence body")
	}
	relPath := "replication/replica-metadata/" + url.PathEscape(bucket)
	return c.replicationRepairPost(ctx, relPath, input.Body, FeatureReplicationReplicaMetadataRepair)
}

func (c *RustfsAdmin) replicationRepairPost(ctx context.Context, relPath string, body []byte, feature Feature) (ReplicationMetadataRepairResult, error) {
	if err := c.CheckFeature(ctx, feature); err != nil {
		return ReplicationMetadataRepairResult{}, err
	}

	reqData := RequestData{
		Method:        http.MethodPost,
		RelPath:       relPath,
		Content:       body,
		CustomHeaders: replicationEvidenceHeaders(body),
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
