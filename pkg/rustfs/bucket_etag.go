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
	"net/url"
	"strings"
)

// FeatureBucketETagAlgorithm is the per-bucket ETag algorithm override
// (GET/PUT/DELETE /rustfs/admin/v3/bucket-etag/{bucket}), added in RustFS
// 1.1.0.
const FeatureBucketETagAlgorithm Feature = "bucket ETag algorithm"

// BucketETagAlgorithm is the per-bucket ETag algorithm setting. An empty
// Algorithm means the bucket has no override and uses the server default.
type BucketETagAlgorithm struct {
	Bucket    string `json:"bucket"`
	Algorithm string `json:"algorithm"`
}

func init() {
	registerFeature(FeatureBucketETagAlgorithm, featureSpec{
		route:      "GET/PUT/DELETE /rustfs/admin/v3/bucket-etag/{bucket}",
		minVersion: &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"},
	})
}

func bucketETagPath(bucket string) string {
	return "bucket-etag/" + url.PathEscape(bucket)
}

// GetBucketETagAlgorithm reads GET /rustfs/admin/v3/bucket-etag/{bucket}. The
// server answers {"bucket":"b","algorithm":null} when the bucket has no
// override, and NoSuchBucket when the bucket is missing.
func (c *RustfsAdmin) GetBucketETagAlgorithm(ctx context.Context, bucket string) (BucketETagAlgorithm, error) {
	if strings.TrimSpace(bucket) == "" {
		return BucketETagAlgorithm{}, errors.New("bucket name is required")
	}
	if err := c.CheckFeature(ctx, FeatureBucketETagAlgorithm); err != nil {
		return BucketETagAlgorithm{}, err
	}

	reqData := RequestData{
		Method:  http.MethodGet,
		RelPath: bucketETagPath(bucket),
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return BucketETagAlgorithm{}, c.featureErrorPreservingCode(ctx, err, FeatureBucketETagAlgorithm)
	}
	defer drainClose(resp)

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return BucketETagAlgorithm{}, fmt.Errorf("read bucket ETag algorithm response: %w", err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return BucketETagAlgorithm{Bucket: bucket}, nil
	}
	var setting BucketETagAlgorithm
	if err := json.Unmarshal(raw, &setting); err != nil {
		return BucketETagAlgorithm{}, fmt.Errorf("decode bucket ETag algorithm: %w", err)
	}
	if setting.Bucket == "" {
		setting.Bucket = bucket
	}
	return setting, nil
}

// SetBucketETagAlgorithm writes PUT /rustfs/admin/v3/bucket-etag/{bucket} with
// {"algorithm":"md5|xxh3"}. The server returns the normalized setting.
func (c *RustfsAdmin) SetBucketETagAlgorithm(ctx context.Context, bucket, algorithm string) (BucketETagAlgorithm, error) {
	if strings.TrimSpace(bucket) == "" {
		return BucketETagAlgorithm{}, errors.New("bucket name is required")
	}
	if err := c.CheckFeature(ctx, FeatureBucketETagAlgorithm); err != nil {
		return BucketETagAlgorithm{}, err
	}

	body, err := json.Marshal(struct {
		Algorithm string `json:"algorithm"`
	}{Algorithm: algorithm})
	if err != nil {
		return BucketETagAlgorithm{}, err
	}

	resp, err := c.doRequest(ctx, RequestData{
		Method:  http.MethodPut,
		RelPath: bucketETagPath(bucket),
		Content: body,
	})
	if err != nil {
		return BucketETagAlgorithm{}, c.featureErrorPreservingCode(ctx, err, FeatureBucketETagAlgorithm)
	}
	defer drainClose(resp)

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return BucketETagAlgorithm{}, fmt.Errorf("read bucket ETag algorithm update response: %w", err)
	}
	setting := BucketETagAlgorithm{Algorithm: algorithm}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &setting); err != nil {
			return BucketETagAlgorithm{}, fmt.Errorf("decode bucket ETag algorithm update: %w", err)
		}
	}
	if setting.Bucket == "" {
		setting.Bucket = bucket
	}
	if setting.Algorithm == "" {
		setting.Algorithm = algorithm
	}
	return setting, nil
}

// DeleteBucketETagAlgorithm clears the override with DELETE
// /rustfs/admin/v3/bucket-etag/{bucket}. The bucket itself is never deleted.
func (c *RustfsAdmin) DeleteBucketETagAlgorithm(ctx context.Context, bucket string) error {
	if strings.TrimSpace(bucket) == "" {
		return errors.New("bucket name is required")
	}
	if err := c.CheckFeature(ctx, FeatureBucketETagAlgorithm); err != nil {
		return err
	}

	resp, err := c.doRequest(ctx, RequestData{
		Method:  http.MethodDelete,
		RelPath: bucketETagPath(bucket),
	})
	if err != nil {
		return c.featureErrorPreservingCode(ctx, err, FeatureBucketETagAlgorithm)
	}
	drainClose(resp)
	return nil
}
