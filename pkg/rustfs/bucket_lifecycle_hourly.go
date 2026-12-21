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

// canonicalHourlyLifecycleJSON renders a normalized document with recursively
// sorted object keys and compact whitespace, so pretty-printed, reordered and
// revision-bearing documents compare semantically.
func canonicalHourlyLifecycleJSON(document string) (string, error) {
	normalized, err := NormalizeBucketLifecycleHourlyDocument(document)
	if err != nil {
		return "", err
	}
	decoder := json.NewDecoder(strings.NewReader(normalized))
	decoder.UseNumber()
	var value map[string]any
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(canonical), nil
}

// BucketLifecycleHourlyDocumentsEqual reports whether two hourly lifecycle
// documents describe the same configuration. It ignores formatting, key order,
// and a server-managed revision field.
func BucketLifecycleHourlyDocumentsEqual(left, right string) bool {
	canonicalLeft, errLeft := canonicalHourlyLifecycleJSON(left)
	canonicalRight, errRight := canonicalHourlyLifecycleJSON(right)
	return errLeft == nil && errRight == nil && canonicalLeft == canonicalRight
}

func decodeBucketLifecycleHourly(raw []byte, responseHeaders http.Header, bucket string) (BucketLifecycleHourly, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return BucketLifecycleHourly{}, fmt.Errorf("hourly lifecycle configuration from %s: empty response body", bucket)
	}

	configuration := BucketLifecycleHourly{RawJSON: string(raw)}
	var wire struct {
		Version  uint32          `json:"version"`
		Revision string          `json:"revision"`
		Rules    json.RawMessage `json:"rules"`
	}
	if err := json.Unmarshal(trimmed, &wire); err != nil {
		return BucketLifecycleHourly{}, fmt.Errorf("decode hourly lifecycle configuration: %w", err)
	}
	configuration.Version = wire.Version
	configuration.Rules = wire.Rules
	configuration.Revision = wire.Revision
	if configuration.Revision == "" && responseHeaders != nil {
		if etag := bytes.TrimSpace([]byte(responseHeaders.Get("ETag"))); len(etag) > 0 {
			configuration.Revision = strings.Trim(string(etag), `"`)
		}
	}
	document, err := NormalizeBucketLifecycleHourlyDocument(string(trimmed))
	if err != nil {
		return BucketLifecycleHourly{}, fmt.Errorf("hourly lifecycle configuration from %s: %w", bucket, err)
	}
	configuration.Document = document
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

	_, headers, body, err := c.adminV4Request(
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
	configuration, err := decodeBucketLifecycleHourly(body, headers, bucket)
	if err != nil {
		return BucketLifecycleHourly{}, fmt.Errorf("read bucket hourly lifecycle configuration: %w", err)
	}
	return configuration, nil
}

// validateHourlyLifecycleRevision strips optional surrounding quotes and
// rejects characters that are unsafe in an If-Match header. Empty is allowed:
// the server requires a revision and callers read one first when needed.
func validateHourlyLifecycleRevision(revision string) (string, error) {
	trimmed := strings.Trim(strings.TrimSpace(revision), `"`)
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == ':' {
			continue
		}
		return "", fmt.Errorf("hourly lifecycle revision %q contains invalid character %q", truncatedPreview(trimmed), c)
	}
	return trimmed, nil
}

func truncatedPreview(value string) string {
	const limit = 64
	if len(value) > limit {
		return value[:limit] + "..."
	}
	return value
}

// PutBucketLifecycleHourly replaces the hourly configuration with PUT// PutBucketLifecycleHourly replaces the hourly configuration with PUT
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

	trimmedRevision, err := validateHourlyLifecycleRevision(revision)
	if err != nil {
		return BucketLifecycleHourly{}, err
	}
	headers := http.Header{}
	headers.Set("Content-Type", "application/json")
	if trimmedRevision != "" {
		headers.Set("If-Match", `"`+trimmedRevision+`"`)
	}

	_, responseHeaders, body, err := c.adminV4Request(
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
	if len(bytes.TrimSpace(body)) == 0 {
		// An empty write response carries no new revision. Never reuse the old
		// If-Match value: read the configuration back and take the revision the
		// server now reports, or fail explicitly when that read is not possible.
		readBack, readErr := c.GetBucketLifecycleHourly(ctx, bucket)
		if readErr != nil {
			return BucketLifecycleHourly{}, fmt.Errorf(
				"write bucket hourly lifecycle configuration: server returned an empty response body and reading the configuration back failed: %w",
				readErr,
			)
		}
		if readBack.Revision == "" {
			return BucketLifecycleHourly{}, errors.New(
				"write bucket hourly lifecycle configuration: server returned an empty response body and the subsequent read reported no revision",
			)
		}
		return readBack, nil
	}
	written, err := decodeBucketLifecycleHourly(body, responseHeaders, bucket)
	if err != nil {
		return BucketLifecycleHourly{}, err
	}
	if written.Revision == "" {
		readBack, readErr := c.GetBucketLifecycleHourly(ctx, bucket)
		if readErr != nil {
			return BucketLifecycleHourly{}, fmt.Errorf(
				"write bucket hourly lifecycle configuration: the server response carried no revision and reading the configuration back failed: %w",
				readErr,
			)
		}
		written.Revision = readBack.Revision
		if written.Revision == "" {
			return BucketLifecycleHourly{}, errors.New(
				"write bucket hourly lifecycle configuration: the server response carried no revision and the subsequent read reported none",
			)
		}
	}
	return written, nil
}
