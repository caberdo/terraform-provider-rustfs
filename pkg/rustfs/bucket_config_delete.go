// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"net/http"
	"net/url"
)

const (
	// FeatureBucketNotificationDelete is the configuration-only bucket
	// notification delete (DELETE /{bucket}?notification). RustFS 1.1.0 added
	// the route; earlier servers only clear the configuration with an empty
	// PutBucketNotificationConfiguration.
	FeatureBucketNotificationDelete Feature = "bucket notification configuration delete"

	// FeatureBucketLoggingDelete is the configuration-only bucket logging
	// delete (DELETE /{bucket}?logging). RustFS 1.1.0 added the route; earlier
	// servers only disable logging with an empty PutBucketLogging.
	FeatureBucketLoggingDelete Feature = "bucket logging configuration delete"
)

func init() {
	minBucketConfigDelete := &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"}
	registerFeature(FeatureBucketNotificationDelete, featureSpec{
		route:      "DELETE /{bucket}?notification",
		minVersion: minBucketConfigDelete,
	})
	registerFeature(FeatureBucketLoggingDelete, featureSpec{
		route:      "DELETE /{bucket}?logging",
		minVersion: minBucketConfigDelete,
	})
}

// DeleteBucketNotificationConfig removes a bucket's notification
// configuration without deleting the bucket or its objects
// (DELETE /{bucket}?notification on RustFS 1.1.0 or later). It is an S3 data
// plane request signed with the S3 service scope, not the admin scope. An
// optional expected bucket owner is sent as x-amz-expected-bucket-owner. The
// request is not retried so a transient failure cannot replay a delete.
func (c *RustfsAdmin) DeleteBucketNotificationConfig(ctx context.Context, bucket string, expectedBucketOwner ...string) error {
	owner := ""
	if len(expectedBucketOwner) > 0 {
		owner = expectedBucketOwner[0]
	}
	return c.deleteBucketConfig(ctx, bucket, "notification", FeatureBucketNotificationDelete, owner)
}

// DeleteBucketLoggingConfig disables access logging for a bucket without
// deleting the bucket or its objects (DELETE /{bucket}?logging on RustFS 1.1.0
// or later). It uses the S3 data plane signing scope. The request is not
// retried.
func (c *RustfsAdmin) DeleteBucketLoggingConfig(ctx context.Context, bucket string) error {
	return c.deleteBucketConfig(ctx, bucket, "logging", FeatureBucketLoggingDelete, "")
}

func (c *RustfsAdmin) deleteBucketConfig(ctx context.Context, bucket, subresource string, feature Feature, expectedBucketOwner string) error {
	if err := c.CheckFeature(ctx, feature); err != nil {
		return err
	}

	headers := http.Header{}
	if expectedBucketOwner != "" {
		headers.Set("x-amz-expected-bucket-owner", expectedBucketOwner)
	}
	// The bucket-configuration deletes are S3 data plane routes, so they are
	// signed with the S3 service scope (us-east-1, matching the provider's S3
	// client) instead of the admin client's historical us-east-01 scope.
	s3Client := c.ForService(ServiceS3)
	resp, err := s3Client.Do(ctx, RequestData{
		Method:        http.MethodDelete,
		RelPath:       url.PathEscape(bucket) + "?" + subresource,
		CustomHeaders: headers,
	})
	if err != nil {
		return c.featureErrorPreservingCode(ctx, err, feature)
	}
	defer drainClose(resp)
	return nil
}
