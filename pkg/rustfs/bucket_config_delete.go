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
// plane request signed with the same credentials as the admin routes. The
// request is not retried so a transient failure cannot replay a delete.
func (c *RustfsAdmin) DeleteBucketNotificationConfig(ctx context.Context, bucket string) error {
	return c.deleteBucketConfig(ctx, bucket, "notification", FeatureBucketNotificationDelete)
}

// DeleteBucketLoggingConfig disables access logging for a bucket without
// deleting the bucket or its objects (DELETE /{bucket}?logging on RustFS 1.1.0
// or later). The request is not retried.
func (c *RustfsAdmin) DeleteBucketLoggingConfig(ctx context.Context, bucket string) error {
	return c.deleteBucketConfig(ctx, bucket, "logging", FeatureBucketLoggingDelete)
}

// DeleteBucketNotificationConfiguration is an alias for
// DeleteBucketNotificationConfig using the S3 API's configuration spelling.
func (c *RustfsAdmin) DeleteBucketNotificationConfiguration(ctx context.Context, bucket string) error {
	return c.DeleteBucketNotificationConfig(ctx, bucket)
}

// DeleteBucketLogging is an alias for DeleteBucketLoggingConfig using the S3
// API operation spelling.
func (c *RustfsAdmin) DeleteBucketLogging(ctx context.Context, bucket string) error {
	return c.DeleteBucketLoggingConfig(ctx, bucket)
}

func (c *RustfsAdmin) deleteBucketConfig(ctx context.Context, bucket, subresource string, feature Feature) error {
	if err := c.CheckFeature(ctx, feature); err != nil {
		return err
	}

	reqData := RequestData{
		Method:  http.MethodDelete,
		RelPath: url.PathEscape(bucket) + "?" + subresource,
	}
	resp, err := c.DoDirectRequest(ctx, reqData)
	if err != nil {
		return c.featureErrorPreservingCode(ctx, err, feature)
	}
	defer drainClose(resp)
	return nil
}
