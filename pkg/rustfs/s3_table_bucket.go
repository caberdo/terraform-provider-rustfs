// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// FeatureS3TablesControlPlane is the RustFS 1.1.0 S3 Tables control plane
// (PUT/GET/DELETE /buckets and GET /buckets listings). It is deliberately
// distinct from FeatureTableBucket, which covers the pre-1.1.0 Iceberg REST
// catalog switch on an ordinary S3 bucket.
const FeatureS3TablesControlPlane Feature = "the S3 Tables control plane"

const (
	// TableBucketTypeCustomer selects customer-owned table buckets in a
	// listing. It is the server's default when type is omitted.
	TableBucketTypeCustomer = "customer"
	// TableBucketTypeAWS selects AWS-owned table buckets.
	TableBucketTypeAWS = "aws"
)

// TableBucketSummary is one S3 Tables table bucket as the control plane
// reports it. The server returns the same shape in GET /buckets/{arn} and as
// each element of GET /buckets.
type TableBucketSummary struct {
	ARN            string `json:"arn"`
	Name           string `json:"name"`
	OwnerAccountID string `json:"ownerAccountId"`
	CreatedAt      string `json:"createdAt"`
	TableBucketID  string `json:"tableBucketId,omitempty"`
}

// TableBucketList is one page of GET /buckets. ContinuationToken is empty when
// there are no further pages.
type TableBucketList struct {
	TableBuckets      []TableBucketSummary `json:"tableBuckets"`
	ContinuationToken string               `json:"continuationToken,omitempty"`
}

// TableBucketListOptions narrows and pages a ListTableBuckets call. Zero values
// are omitted from the query string.
type TableBucketListOptions struct {
	Prefix            string
	ContinuationToken string
	MaxBuckets        int
	Type              string
}

// TableBucketARN is a parsed S3 Tables table bucket ARN of the form
// arn:<partition>:s3tables:<region>:<account>:bucket/<name>.
type TableBucketARN struct {
	Partition string
	Region    string
	AccountID string
	Name      string
}

type createTableBucketRequest struct {
	Name string `json:"name"`
}

type createTableBucketResponse struct {
	ARN string `json:"arn"`
}

var (
	tableBucketNamePattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$`)
	tableBucketPartitionPattern = regexp.MustCompile(`^aws(-[a-z0-9]+)*$`)
	tableBucketAccountPattern   = regexp.MustCompile(`^[0-9]*$`)
)

// ValidateTableBucketName applies the server's table bucket name rules before a
// request is sent: 3 to 63 lowercase letters, digits or hyphens, starting and
// ending with a letter or digit, and neither "rustfs" nor a "rustfs-v-" name.
// The server remains authoritative; this only turns an obvious mistake into a
// clear diagnostic without a round trip.
func ValidateTableBucketName(name string) error {
	switch {
	case name == "":
		return errors.New("table bucket name is required")
	case len(name) < 3 || len(name) > 63:
		return fmt.Errorf("table bucket name %q must be 3 to 63 characters long", name)
	case !tableBucketNamePattern.MatchString(name):
		return fmt.Errorf(
			"table bucket name %q may contain only lowercase letters, digits and hyphens, and must start and end with a letter or digit",
			name,
		)
	case name == "rustfs":
		return fmt.Errorf("table bucket name %q is reserved", name)
	case strings.HasPrefix(name, "rustfs-v-"):
		return fmt.Errorf("table bucket name %q is reserved: names may not start with rustfs-v-", name)
	}
	return nil
}

// ParseTableBucketARN validates the ARN shape the S3 Tables control plane
// addresses by (the ARN is a percent-encoded path segment on GET/DELETE) and
// extracts its parts. The partition must be an aws partition (aws, aws-cn,
// aws-us-gov, ...) and the account segment may be empty or contain only
// digits. Allowing an empty account avoids rejecting an ARN the server shapes
// itself; the live RustFS 1.1.0 ARN shape remains a probe follow-up.
func ParseTableBucketARN(raw string) (TableBucketARN, error) {
	const shape = "arn:<partition>:s3tables:<region>:<account>:bucket/<name>"
	parts := strings.SplitN(raw, ":", 6)
	if len(parts) != 6 || parts[0] != "arn" {
		return TableBucketARN{}, fmt.Errorf("invalid table bucket ARN %q: expected %s", raw, shape)
	}
	if parts[1] == "" {
		return TableBucketARN{}, fmt.Errorf("invalid table bucket ARN %q: missing partition (expected %s)", raw, shape)
	}
	if !tableBucketPartitionPattern.MatchString(parts[1]) {
		return TableBucketARN{}, fmt.Errorf("invalid table bucket ARN %q: invalid partition %q (expected aws, aws-cn, aws-us-gov or another aws-* partition)", raw, parts[1])
	}
	if parts[2] != ServiceS3Tables {
		return TableBucketARN{}, fmt.Errorf("invalid table bucket ARN %q: service must be %q (expected %s)", raw, ServiceS3Tables, shape)
	}
	if parts[3] == "" || strings.TrimSpace(parts[3]) != parts[3] {
		return TableBucketARN{}, fmt.Errorf("invalid table bucket ARN %q: missing region (expected %s)", raw, shape)
	}
	if !tableBucketAccountPattern.MatchString(parts[4]) {
		return TableBucketARN{}, fmt.Errorf("invalid table bucket ARN %q: account id %q must be empty or contain only digits", raw, parts[4])
	}
	if !strings.HasPrefix(parts[5], "bucket/") {
		return TableBucketARN{}, fmt.Errorf("invalid table bucket ARN %q: resource must be bucket/<name> (expected %s)", raw, shape)
	}
	name := strings.TrimPrefix(parts[5], "bucket/")
	if strings.Contains(name, "/") {
		return TableBucketARN{}, fmt.Errorf("invalid table bucket ARN %q: resource must be bucket/<name>", raw)
	}
	if err := ValidateTableBucketName(name); err != nil {
		return TableBucketARN{}, fmt.Errorf("invalid table bucket ARN %q: %w", raw, err)
	}
	return TableBucketARN{
		Partition: parts[1],
		Region:    parts[3],
		AccountID: parts[4],
		Name:      name,
	}, nil
}

// ParseTableBucketARNForRegion parses raw and requires its region to equal the
// signing region. RustFS 1.1.0 rejects a SigV4 credential scope whose region
// differs from the server region, and the table bucket ARN must carry the same
// region.
func ParseTableBucketARNForRegion(raw, region string) (TableBucketARN, error) {
	parsed, err := ParseTableBucketARN(raw)
	if err != nil {
		return TableBucketARN{}, err
	}
	if region != "" && parsed.Region != region {
		return TableBucketARN{}, fmt.Errorf(
			"table bucket ARN %q is in region %q, but the s3tables client signs for region %q; RustFS requires the ARN region and the signing region to match",
			raw, parsed.Region, region,
		)
	}
	return parsed, nil
}

// IsS3TableBucketNotFound reports whether err is the S3 Tables control plane's
// structured NotFoundException. A bare 404/501 is not treated as a missing
// bucket: it may be an unimplemented route on an older server.
func IsS3TableBucketNotFound(err error) bool {
	return IsAPIErrorCode(err, "NotFoundException")
}

// S3TablesClient talks to the RustFS 1.1.0 S3 Tables control plane over a
// ServiceClient signed for service "s3tables" and the selected signing region
// (default us-east-1, never the admin scope's us-east-01). Build it with
// RustfsAdmin.S3Tables.
type S3TablesClient struct {
	admin   *RustfsAdmin
	service ServiceClient
}

// S3Tables returns a client for the S3 Tables control plane. The signing region
// defaults to DefaultServiceSigningRegion and can be changed with
// WithSigningRegion.
func (c *RustfsAdmin) S3Tables(opts ...ServiceOption) S3TablesClient {
	return S3TablesClient{
		admin:   c,
		service: c.ForService(ServiceS3Tables, opts...),
	}
}

// Service returns the SigV4 signing service, "s3tables".
func (c S3TablesClient) Service() string {
	return c.service.Service()
}

// SigningRegion returns the SigV4 signing region.
func (c S3TablesClient) SigningRegion() string {
	return c.service.SigningRegion()
}

// tableBucketPath builds "buckets/<percent-encoded ARN>". The server parses the
// path segment as a percent-encoded ARN, so every character outside the RFC
// 3986 unreserved set is escaped (including ':' and '/').
func (c S3TablesClient) tableBucketPath(arn string) (string, error) {
	if _, err := ParseTableBucketARNForRegion(arn, c.SigningRegion()); err != nil {
		return "", err
	}
	return "buckets/" + escapeTableBucketARNSegment(arn), nil
}

func escapeTableBucketARNSegment(arn string) string {
	const hex = "0123456789ABCDEF"
	var builder strings.Builder
	builder.Grow(len(arn) + 16)
	for i := 0; i < len(arn); i++ {
		ch := arn[i]
		switch {
		case ch >= 'A' && ch <= 'Z',
			ch >= 'a' && ch <= 'z',
			ch >= '0' && ch <= '9',
			ch == '-', ch == '.', ch == '_', ch == '~':
			builder.WriteByte(ch)
		default:
			builder.WriteByte('%')
			builder.WriteByte(hex[ch>>4])
			builder.WriteByte(hex[ch&0x0F])
		}
	}
	return builder.String()
}

// CreateTableBucket creates a table bucket (PUT /buckets) and returns the ARN
// the server assigns. RustFS 1.1.0 accepts only the name and returns only the
// ARN; call GetTableBucket to read the summary fields.
func (c S3TablesClient) CreateTableBucket(ctx context.Context, name string) (string, error) {
	if err := ValidateTableBucketName(name); err != nil {
		return "", err
	}
	if err := c.admin.CheckFeature(ctx, FeatureS3TablesControlPlane); err != nil {
		return "", err
	}
	var out createTableBucketResponse
	if err := c.service.PutJSON(ctx, "buckets", nil, createTableBucketRequest{Name: name}, &out); err != nil {
		return "", c.admin.featureErrorPreservingCode(ctx, err, FeatureS3TablesControlPlane)
	}
	arn := strings.TrimSpace(out.ARN)
	if arn == "" {
		return "", errors.New("RustFS created the table bucket but returned no ARN")
	}
	if _, err := ParseTableBucketARN(arn); err != nil {
		return "", fmt.Errorf("RustFS returned an invalid table bucket ARN: %w", err)
	}
	return arn, nil
}

// GetTableBucket reads one table bucket (GET /buckets/{arn}). The ARN must be
// URL-addressed; it is percent-encoded as a single path segment.
func (c S3TablesClient) GetTableBucket(ctx context.Context, arn string) (TableBucketSummary, error) {
	path, err := c.tableBucketPath(arn)
	if err != nil {
		return TableBucketSummary{}, err
	}
	if err := c.admin.CheckFeature(ctx, FeatureS3TablesControlPlane); err != nil {
		return TableBucketSummary{}, err
	}
	var out TableBucketSummary
	if err := c.service.GetJSON(ctx, path, nil, &out); err != nil {
		return TableBucketSummary{}, c.admin.featureErrorPreservingCode(ctx, err, FeatureS3TablesControlPlane)
	}
	if out.ARN == "" {
		out.ARN = arn
	}
	return out, nil
}

// ListTableBuckets reads one page of GET /buckets. Pass the previous page's
// ContinuationToken to fetch the next page.
func (c S3TablesClient) ListTableBuckets(ctx context.Context, options TableBucketListOptions) (TableBucketList, error) {
	if err := c.admin.CheckFeature(ctx, FeatureS3TablesControlPlane); err != nil {
		return TableBucketList{}, err
	}
	query := url.Values{}
	if options.Prefix != "" {
		query.Set("prefix", options.Prefix)
	}
	if options.ContinuationToken != "" {
		query.Set("continuationToken", options.ContinuationToken)
	}
	if options.MaxBuckets > 0 {
		query.Set("maxBuckets", strconv.Itoa(options.MaxBuckets))
	}
	if options.Type != "" {
		query.Set("type", options.Type)
	}
	var out TableBucketList
	if err := c.service.GetJSON(ctx, "buckets", query, &out); err != nil {
		return TableBucketList{}, c.admin.featureErrorPreservingCode(ctx, err, FeatureS3TablesControlPlane)
	}
	return out, nil
}

// DeleteTableBucket deletes one table bucket (DELETE /buckets/{arn}). The
// server answers 204 with no body; a missing bucket answers the structured
// NotFoundException that IsS3TableBucketNotFound recognises.
func (c S3TablesClient) DeleteTableBucket(ctx context.Context, arn string) error {
	path, err := c.tableBucketPath(arn)
	if err != nil {
		return err
	}
	if err := c.admin.CheckFeature(ctx, FeatureS3TablesControlPlane); err != nil {
		return err
	}
	if err := c.service.DeleteJSON(ctx, path, nil, nil, nil); err != nil {
		return c.admin.featureErrorPreservingCode(ctx, err, FeatureS3TablesControlPlane)
	}
	return nil
}

func init() {
	registerFeature(FeatureS3TablesControlPlane, featureSpec{
		route:      "PUT/GET/DELETE /buckets",
		minVersion: &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"},
	})
}
