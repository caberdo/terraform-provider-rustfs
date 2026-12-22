// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	// FeatureS3Vectors is the RustFS 1.1.0 S3 Vectors vector-bucket, policy and
	// tagging surface, served on the signed s3vectors service client.
	FeatureS3Vectors Feature = "S3 Vectors vector buckets"

	// FeatureS3VectorsIndex is the RustFS 1.1.0 S3 Vectors index surface,
	// registered separately so an index diagnostic names its own operation.
	FeatureS3VectorsIndex Feature = "S3 Vectors indexes"
)

func init() {
	registerFeature(FeatureS3Vectors, featureSpec{
		route: "POST /CreateVectorBucket",
		// The s3vectors gateway, vector buckets, bucket policies, tags and the
		// index operations first ship in RustFS 1.1.0.
		minVersion: &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"},
	})
}

// VectorBucket is the vector-bucket state RustFS reports from GetVectorBucket.
// CreationTime is the wire creationTime in epoch seconds.
type VectorBucket struct {
	Name         string  `json:"vectorBucketName"`
	ARN          string  `json:"vectorBucketArn"`
	CreationTime float64 `json:"creationTime"`
}

// CreatedAt formats the bucket creation time as UTC RFC3339.
func (b VectorBucket) CreatedAt() string {
	return FormatVectorCreationTime(b.CreationTime)
}

// FormatVectorCreationTime converts the numeric epoch-seconds creationTime the
// S3 Vectors API returns into UTC RFC3339. The bucket resource and the bucket
// data source share this formatter so both expose the same state string.
func FormatVectorCreationTime(seconds float64) string {
	if seconds <= 0 {
		return ""
	}
	return time.Unix(int64(seconds), 0).UTC().Format(time.RFC3339)
}

// VectorBucketSummary is one entry of ListVectorBuckets.
type VectorBucketSummary struct {
	Name         string  `json:"vectorBucketName"`
	ARN          string  `json:"vectorBucketArn"`
	CreationTime float64 `json:"creationTime"`
}

// CreatedAt formats the summary creation time as UTC RFC3339.
func (b VectorBucketSummary) CreatedAt() string {
	return FormatVectorCreationTime(b.CreationTime)
}

// VectorBucketList is one page of ListVectorBuckets.
type VectorBucketList struct {
	Buckets   []VectorBucketSummary `json:"vectorBuckets"`
	NextToken string                `json:"nextToken,omitempty"`
}

// VectorBucketARN formats the S3 Vectors bucket ARN for a deployment region.
// RustFS uses an empty account segment: arn:aws:s3vectors:<region>::bucket/<name>.
func VectorBucketARN(region, name string) string {
	if region == "" {
		region = DefaultServiceSigningRegion
	}
	return "arn:aws:s3vectors:" + region + "::bucket/" + name
}

// checkVectorServiceFeature rejects an older server before a signed s3vectors
// request is sent, and rejects a zero-value ServiceClient the same way instead
// of dereferencing a nil admin client.
func (c ServiceClient) checkVectorServiceFeature(ctx context.Context, feature Feature) error {
	if c.admin == nil {
		return errors.New("ServiceClient was not built with RustfsAdmin.ForService")
	}
	return c.admin.CheckFeature(ctx, feature)
}

// vectorBucketSelector addresses a bucket by name or by ARN. RustFS accepts
// exactly one of vectorBucketName and vectorBucketArn on every bucket route.
func vectorBucketSelector(nameOrARN string) map[string]string {
	if strings.HasPrefix(nameOrARN, "arn:") {
		return map[string]string{"vectorBucketArn": nameOrARN}
	}
	return map[string]string{"vectorBucketName": nameOrARN}
}

// CreateVectorBucket creates a vector bucket (POST /CreateVectorBucket) and
// returns its name and ARN. The response carries only the ARN; callers that
// need the creation time call GetVectorBucket afterwards.
func (c ServiceClient) CreateVectorBucket(ctx context.Context, name string) (VectorBucket, error) {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3Vectors); err != nil {
		return VectorBucket{}, err
	}

	request := struct {
		VectorBucketName string `json:"vectorBucketName"`
	}{VectorBucketName: name}
	var response struct {
		ARN string `json:"vectorBucketArn"`
	}
	if err := c.PostJSON(ctx, "CreateVectorBucket", nil, request, &response); err != nil {
		return VectorBucket{}, err
	}
	if response.ARN == "" {
		return VectorBucket{}, errors.New("CreateVectorBucket response did not include vectorBucketArn")
	}
	return VectorBucket{Name: name, ARN: response.ARN}, nil
}

// GetVectorBucket reads one vector bucket (POST /GetVectorBucket). nameOrARN
// may be the bucket name or its ARN.
func (c ServiceClient) GetVectorBucket(ctx context.Context, nameOrARN string) (VectorBucket, error) {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3Vectors); err != nil {
		return VectorBucket{}, err
	}

	var response struct {
		Bucket VectorBucket `json:"vectorBucket"`
	}
	if err := c.PostJSON(ctx, "GetVectorBucket", nil, vectorBucketSelector(nameOrARN), &response); err != nil {
		return VectorBucket{}, err
	}
	if response.Bucket.Name == "" {
		return VectorBucket{}, errors.New("GetVectorBucket response did not include vectorBucket")
	}
	return response.Bucket, nil
}

// DeleteVectorBucket deletes one vector bucket (POST /DeleteVectorBucket).
// A missing bucket is reported as NotFoundException; a bucket whose indexes or
// objects are still awaiting maintenance retirement is reported as 409
// ConflictException and is not retried.
func (c ServiceClient) DeleteVectorBucket(ctx context.Context, nameOrARN string) error {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3Vectors); err != nil {
		return err
	}
	return c.PostJSON(ctx, "DeleteVectorBucket", nil, vectorBucketSelector(nameOrARN), nil)
}

// ListVectorBuckets reads one page of vector buckets (POST /ListVectorBuckets).
// Pass an empty nextToken for the first page. The server owns the ordering;
// callers that need a stable presentation sort by name themselves.
func (c ServiceClient) ListVectorBuckets(ctx context.Context, nextToken string) (VectorBucketList, error) {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3Vectors); err != nil {
		return VectorBucketList{}, err
	}

	request := struct {
		NextToken string `json:"nextToken,omitempty"`
	}{NextToken: nextToken}
	var response VectorBucketList
	if err := c.PostJSON(ctx, "ListVectorBuckets", nil, request, &response); err != nil {
		return VectorBucketList{}, err
	}
	return response, nil
}

// PutVectorBucketPolicy sets the bucket policy document (POST
// /PutVectorBucketPolicy). The document is sent verbatim; the server enforces
// the 20 KiB cap and rejects wildcard/public principals.
func (c ServiceClient) PutVectorBucketPolicy(ctx context.Context, bucketName, policy string) error {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3Vectors); err != nil {
		return err
	}

	request := struct {
		VectorBucketName string `json:"vectorBucketName"`
		Policy           string `json:"policy"`
	}{VectorBucketName: bucketName, Policy: policy}
	return c.PostJSON(ctx, "PutVectorBucketPolicy", nil, request, nil)
}

// GetVectorBucketPolicy reads the bucket policy document (POST
// /GetVectorBucketPolicy). An absent policy is reported by the server as
// NotFoundException.
func (c ServiceClient) GetVectorBucketPolicy(ctx context.Context, bucketName string) (string, error) {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3Vectors); err != nil {
		return "", err
	}

	request := struct {
		VectorBucketName string `json:"vectorBucketName"`
	}{VectorBucketName: bucketName}
	var response struct {
		Policy string `json:"policy"`
	}
	if err := c.PostJSON(ctx, "GetVectorBucketPolicy", nil, request, &response); err != nil {
		return "", err
	}
	return response.Policy, nil
}

// DeleteVectorBucketPolicy removes the bucket policy document (POST
// /DeleteVectorBucketPolicy).
func (c ServiceClient) DeleteVectorBucketPolicy(ctx context.Context, bucketName string) error {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3Vectors); err != nil {
		return err
	}

	request := struct {
		VectorBucketName string `json:"vectorBucketName"`
	}{VectorBucketName: bucketName}
	return c.PostJSON(ctx, "DeleteVectorBucketPolicy", nil, request, nil)
}

// encodeVectorResourceARN percent-encodes a resource ARN for the S3 Vectors
// /tags/{resourceArn} path segment. RustFS expects one encoded label on the
// wire (colons and slashes escaped) and verifies the SigV4 canonical URI
// double-encoded under /tags; ServiceClient passes RelPath verbatim so the
// signed path reaches the wire exactly as encoded here.
func encodeVectorResourceARN(arn string) string {
	return strings.ReplaceAll(url.PathEscape(arn), ":", "%3A")
}

// ListVectorTags reads every tag on a resource (GET /tags/{resourceArn}).
func (c ServiceClient) ListVectorTags(ctx context.Context, resourceARN string) (map[string]string, error) {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3Vectors); err != nil {
		return nil, err
	}

	var response struct {
		Tags map[string]string `json:"tags"`
	}
	if err := c.GetJSON(ctx, "tags/"+encodeVectorResourceARN(resourceARN), nil, &response); err != nil {
		return nil, err
	}
	if response.Tags == nil {
		response.Tags = map[string]string{}
	}
	return response.Tags, nil
}

// TagVectorResource adds or replaces tags on a resource (POST
// /tags/{resourceArn}).
func (c ServiceClient) TagVectorResource(ctx context.Context, resourceARN string, tags map[string]string) error {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3Vectors); err != nil {
		return err
	}

	request := struct {
		Tags map[string]string `json:"tags"`
	}{Tags: tags}
	return c.PostJSON(ctx, "tags/"+encodeVectorResourceARN(resourceARN), nil, request, nil)
}

// UntagVectorResource removes tags from a resource (DELETE
// /tags/{resourceArn}?tagKeys=...). The S3 Vectors API takes the keys as
// repeated query parameters and rejects an empty key list or a request body,
// so an empty tagKeys slice is refused before building the request.
func (c ServiceClient) UntagVectorResource(ctx context.Context, resourceARN string, tagKeys []string) error {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3Vectors); err != nil {
		return err
	}
	if len(tagKeys) == 0 {
		return errors.New("UntagVectorResource requires at least one tag key")
	}

	query := url.Values{"tagKeys": tagKeys}
	return c.DeleteJSON(ctx, "tags/"+encodeVectorResourceARN(resourceARN), query, nil, nil)
}

// VectorTagDelta computes the TagResource and UntagResource calls that turn
// current into desired. set holds added keys and keys whose value changed;
// remove is sorted for deterministic requests and diagnostics.
func VectorTagDelta(current, desired map[string]string) (set map[string]string, remove []string) {
	set = make(map[string]string)
	for key, value := range desired {
		if existing, ok := current[key]; !ok || existing != value {
			set[key] = value
		}
	}
	for key := range current {
		if _, ok := desired[key]; !ok {
			remove = append(remove, key)
		}
	}
	sort.Strings(remove)
	return set, remove
}
