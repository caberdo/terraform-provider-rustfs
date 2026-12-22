// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

// FeatureBucketsListParameters is the RustFS 1.1.0 addition to the S3
// ListBuckets API: prefix, max-buckets, continuation-token and bucket-region
// query parameters, together with bucket-region and continuation-token in the
// response. Without those parameters the listing has the unchanged 1.0.x shape.
const FeatureBucketsListParameters Feature = "bucket list parameters"

func init() {
	registerFeature(FeatureBucketsListParameters, featureSpec{
		route:      "GET / (S3 ListBuckets prefix/max-buckets/continuation-token/bucket-region)",
		minVersion: &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"},
	})
}
