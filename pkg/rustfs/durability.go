// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"encoding/json"
)

// BucketDurability represents the per-bucket durability override in RustFS.
// RustFS allows a bucket to override the process-wide durability mode with its
// own "strict", "file-sync", "relaxed" or "none" tier. The override is stored
// in the bucket metadata and consumed by the disk layer at commit points.
type BucketDurability struct {
	Bucket string `json:"bucket"`
	// Mode is the bucket's own durability override. Valid values: strict,
	// file-sync (RustFS 1.1.0 and later), relaxed, none.
	Mode string `json:"mode"`
}

// FeatureBucketDurabilityFileSync is the file-sync bucket durability mode
// added in RustFS 1.1.0 on the existing durability route. The route itself is
// shared with the modes older servers accept, so the resource checks this
// feature only when the planned mode is file-sync.
const FeatureBucketDurabilityFileSync Feature = "bucket durability file-sync"

// GetBucketDurability returns the durability override for the given bucket. When
// the bucket has no override (i.e. it inherits the process-wide mode), the
// server responds with a null mode.
func (c *RustfsAdmin) GetBucketDurability(ctx context.Context, bucket string) (BucketDurability, error) {
	reqData := RequestData{
		Method:  "GET",
		RelPath: "bucket-durability/" + bucket,
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return BucketDurability{}, err
	}
	defer drainClose(resp)
	var d BucketDurability
	err = json.NewDecoder(resp.Body).Decode(&d)
	return d, err
}

// SetBucketDurability sets the durability override for the given bucket and
// returns the resulting (normalized) configuration read back from the server.
func (c *RustfsAdmin) SetBucketDurability(ctx context.Context, bucket string, d BucketDurability) (BucketDurability, error) {
	bytes, err := json.Marshal(d)
	if err != nil {
		return BucketDurability{}, err
	}
	reqData := RequestData{
		Method:  "PUT",
		RelPath: "bucket-durability/" + bucket,
		Content: bytes,
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return BucketDurability{}, err
	}
	defer drainClose(resp)
	var read BucketDurability
	err = json.NewDecoder(resp.Body).Decode(&read)
	return read, err
}

// DeleteBucketDurability removes the durability override for the given bucket,
// so the bucket inherits the process-wide durability mode again.
func (c *RustfsAdmin) DeleteBucketDurability(ctx context.Context, bucket string) error {
	reqData := RequestData{
		Method:  "DELETE",
		RelPath: "bucket-durability/" + bucket,
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return err
	}
	defer drainClose(resp)
	return nil
}

func init() {
	registerFeature(FeatureBucketDurabilityFileSync, featureSpec{
		route:      "PUT /rustfs/admin/v3/bucket-durability/{bucket}",
		minVersion: &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"},
	})
}
