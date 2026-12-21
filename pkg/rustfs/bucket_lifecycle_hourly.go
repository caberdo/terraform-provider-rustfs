// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// FeatureBucketLifecycleHourly is the per-bucket hourly lifecycle configuration
// on the v4 admin API (GET/PUT
// /rustfs/admin/v4/buckets/{bucket}/lifecycle/hourly), added in RustFS 1.1.0.
const FeatureBucketLifecycleHourly Feature = "bucket hourly lifecycle configuration"

// BucketLifecycleHourly is one authoritative hourly lifecycle configuration.
//
// RustFS returns {version, revision, rules} on GET/PUT and supplies the revision
// as a quoted ETag header as well. The revision is server-managed and optimistic
// concurrency requires sending it back as If-Match on every PUT; Document is the
// canonical {version, rules} document with the server-managed revision removed,
// which is the shape a PUT accepts (the server rejects unknown fields).
type BucketLifecycleHourly struct {
	Version  uint32          `json:"version"`
	Revision string          `json:"revision"`
	Rules    json.RawMessage `json:"rules"`
	Document string          `json:"-"`
	RawJSON  string          `json:"-"`
}

func init() {
	registerFeature(FeatureBucketLifecycleHourly, featureSpec{
		route:      "GET/PUT /rustfs/admin/v4/buckets/{bucket}/lifecycle/hourly",
		version:    adminVersionV4,
		minVersion: &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"},
	})
}

func hourlyLifecyclePath(bucket string) string {
	return "buckets/" + url.PathEscape(bucket) + "/lifecycle/hourly"
}

// NormalizeBucketLifecycleHourlyDocument canonicalizes an hourly lifecycle
// document. The server-managed revision is stripped so a document copied from a
// GET response can be written back; only version and rules are accepted (the v4
// route rejects unknown fields).
func NormalizeBucketLifecycleHourlyDocument(document string) (string, error) {
	trimmed := strings.TrimSpace(document)
	if trimmed == "" {
		return "", errors.New("hourly lifecycle document is required")
	}
	if !strings.HasPrefix(trimmed, "{") {
		return "", errors.New("hourly lifecycle document must be a JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &fields); err != nil {
		return "", fmt.Errorf("hourly lifecycle document is not valid JSON: %w", err)
	}
	delete(fields, "revision")
	for key := range fields {
		if key != "version" && key != "rules" {
			return "", fmt.Errorf("hourly lifecycle document carries unsupported field %q: the server accepts only version and rules", key)
		}
	}
	version, ok := fields["version"]
	if !ok || len(bytes.TrimSpace(version)) == 0 || string(bytes.TrimSpace(version)) == "null" {
		return "", errors.New("hourly lifecycle document is missing version")
	}
	rules, ok := fields["rules"]
	if !ok || len(bytes.TrimSpace(rules)) == 0 || string(bytes.TrimSpace(rules)) == "null" {
		return "", errors.New("hourly lifecycle document is missing rules")
	}
	canonical, err := json.Marshal(struct {
		Version json.RawMessage `json:"version"`
		Rules   json.RawMessage `json:"rules"`
	}{
		Version: version,
		Rules:   rules,
	})
	if err != nil {
		return "", fmt.Errorf("normalize hourly lifecycle document: %w", err)
	}
	return string(canonical), nil
}

func decodeBucketLifecycleHourly(raw []byte, responseHeaders http.Header, bucket string) (BucketLifecycleHourly, error) {
	configuration := BucketLifecycleHourly{RawJSON: string(raw)}
	if len(bytes.TrimSpace(raw)) > 0 {
		var wire struct {
			Version  uint32          `json:"version"`
			Revision string          `json:"revision"`
			Rules    json.RawMessage `json:"rules"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			return BucketLifecycleHourly{}, fmt.Errorf("decode hourly lifecycle configuration: %w", err)
		}
		configuration.Version = wire.Version
		configuration.Rules = wire.Rules
		configuration.Revision = wire.Revision
	}
	if configuration.Revision == "" && responseHeaders != nil {
		if etag := responseHeaders.Get("ETag"); etag != "" {
			configuration.Revision = strings.Trim(strings.TrimSpace(etag), `"`)
		}
	}
	if configuration.Revision == "" && len(bytes.TrimSpace(raw)) > 0 {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err == nil {
			if revision, ok := fields["revision"]; ok {
				var value string
				if json.Unmarshal(revision, &value) == nil {
					configuration.Revision = value
				}
			}
		}
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		document, err := NormalizeBucketLifecycleHourlyDocument(string(raw))
		if err != nil {
			return BucketLifecycleHourly{}, fmt.Errorf("hourly lifecycle configuration from %s: %w", bucket, err)
		}
		configuration.Document = document
	}
	return configuration, nil
}

// GetBucketLifecycleHourly reads GET
// /rustfs/admin/v4/buckets/{bucket}/lifecycle/hourly. RustFS returns an empty
// rules document with a revision even when the bucket has no hourly rules.
func (c *RustfsAdmin) GetBucketLifecycleHourly(ctx context.Context, bucket string) (BucketLifecycleHourly, error) {
	if strings.TrimSpace(bucket) == "" {
		return BucketLifecycleHourly{}, errors.New("bucket name is required")
	}
	if err := c.CheckFeature(ctx, FeatureBucketLifecycleHourly); err != nil {
		return BucketLifecycleHourly{}, err
	}

	status, headers, body, err := c.adminV4Request(
		ctx,
		http.MethodGet,
		hourlyLifecyclePath(bucket),
		nil,
		nil,
		FeatureBucketLifecycleHourly,
	)
	if err != nil {
		return BucketLifecycleHourly{}, err
	}
	if status < 200 || status > 299 {
		return BucketLifecycleHourly{}, fmt.Errorf("read bucket hourly lifecycle configuration: unexpected status %d", status)
	}
	return decodeBucketLifecycleHourly(body, headers, bucket)
}

// PutBucketLifecycleHourly replaces the hourly configuration with PUT
// /rustfs/admin/v4/buckets/{bucket}/lifecycle/hourly. RustFS requires an
// If-Match revision (the one read from GET) and one payload SHA-256 header; the
// signing transport sets x-amz-content-sha256 over the exact body. A stale
// revision returns a structured 412 PreconditionFailed error, which is left as
// *APIError so the caller can ask the operator to refresh rather than retry.
func (c *RustfsAdmin) PutBucketLifecycleHourly(ctx context.Context, bucket, revision, document string) (BucketLifecycleHourly, error) {
	if strings.TrimSpace(bucket) == "" {
		return BucketLifecycleHourly{}, errors.New("bucket name is required")
	}
	if err := c.CheckFeature(ctx, FeatureBucketLifecycleHourly); err != nil {
		return BucketLifecycleHourly{}, err
	}
	normalized, err := NormalizeBucketLifecycleHourlyDocument(document)
	if err != nil {
		return BucketLifecycleHourly{}, err
	}
	bodyBytes := []byte(normalized)

	headers := http.Header{}
	headers.Set("Content-Type", "application/json")
	if trimmed := strings.Trim(strings.TrimSpace(revision), `"`); trimmed != "" {
		headers.Set("If-Match", `"`+trimmed+`"`)
	}

	status, responseHeaders, body, err := c.adminV4Request(
		ctx,
		http.MethodPut,
		hourlyLifecyclePath(bucket),
		bodyBytes,
		headers,
		FeatureBucketLifecycleHourly,
	)
	if err != nil {
		return BucketLifecycleHourly{}, err
	}
	if status < 200 || status > 299 {
		return BucketLifecycleHourly{}, fmt.Errorf("write bucket hourly lifecycle configuration: unexpected status %d", status)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return BucketLifecycleHourly{
			Version:  1,
			Revision: strings.Trim(strings.TrimSpace(revision), `"`),
			Document: normalized,
		}, nil
	}
	written, err := decodeBucketLifecycleHourly(body, responseHeaders, bucket)
	if err != nil {
		return BucketLifecycleHourly{}, err
	}
	if written.Revision == "" {
		written.Revision = strings.Trim(strings.TrimSpace(revision), `"`)
	}
	if written.Document == "" {
		written.Document = normalized
	}
	return written, nil
}
