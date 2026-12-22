// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"os"
	"regexp"
	"strings"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

// maxVectorSigningRegionLength caps a signing region at the same 63-character
// bound the server applies to list prefixes and resource names; anything longer
// cannot be a valid RustFS region name.
const maxVectorSigningRegionLength = 63

// Vector bucket and index names are 3 to 63 lowercase letters, digits,
// hyphens (and periods for indexes), starting and ending with a letter or
// digit. These patterns validate the documented naming rules at plan time.
var (
	vectorBucketNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
	vectorIndexNamePattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
)

// vectorRegionDocumentation is the shared schema-docs note for the S3 Vectors
// signing region so every resource and data source explains RUSTFS_REGION the
// same way.
const vectorRegionDocumentation = "S3 Vectors calls are signed with the `s3vectors` service in the deployment region. " +
	"The region comes from `RUSTFS_REGION` (default `us-east-1`); when `RUSTFS_REGION` is a " +
	"comma-separated list, the first entry is used, and invalid values fall back to `us-east-1`. " +
	"The signing region must match the region the RustFS server is configured with, or the " +
	"`s3vectors` gateway rejects the request. The admin client's historical `us-east-01` scope " +
	"is never reused."

// vectorServiceRegion is the SigV4 signing region for S3 Vectors calls. RustFS
// defaults RUSTFS_REGION to us-east-1, and the 1.1.0 s3vectors gateway rejects
// a credential scope whose region differs from the server region. The admin
// client's historical us-east-01 scope is never reused.
//
// RustFS 1.1.0 accepts a comma-separated RUSTFS_REGION list; the first entry is
// the primary region and the one the s3vectors gateway verifies. The value is
// trimmed and validated against the lowercase letters, digits and hyphens
// RustFS accepts in a region name. An empty, missing or invalid value falls
// back to us-east-1 (the server default).
func vectorServiceRegion() string {
	raw := os.Getenv("RUSTFS_REGION")
	first, _, _ := strings.Cut(raw, ",")
	region := strings.TrimSpace(first)
	if !validVectorSigningRegion(region) {
		return rustfs.DefaultServiceSigningRegion
	}
	return region
}

// validVectorSigningRegion reports whether region contains only characters
// RustFS accepts in a deployment region name and starts and ends with a
// lowercase letter or digit. Rejecting invalid values keeps the SigV4
// credential scope well formed instead of signing with an arbitrary
// environment value.
func validVectorSigningRegion(region string) bool {
	if region == "" || len(region) > maxVectorSigningRegionLength {
		return false
	}
	first, last := region[0], region[len(region)-1]
	if !isVectorRegionAlnum(first) || !isVectorRegionAlnum(last) {
		return false
	}
	for i := 0; i < len(region); i++ {
		c := region[i]
		if isVectorRegionAlnum(c) || c == '-' {
			continue
		}
		return false
	}
	return true
}

func isVectorRegionAlnum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

// vectorServiceClient builds the signed s3vectors ServiceClient from the
// provider's admin client, reusing its endpoint, credentials, transport and
// user agent.
func vectorServiceClient(client *AllClient) rustfs.ServiceClient {
	return client.RustClient.ForService(rustfs.ServiceS3Vectors, rustfs.WithSigningRegion(vectorServiceRegion()))
}

// vectorErrorDetail keeps the server error text verbatim and appends the
// S3 Vectors kill-switch hint for a 503 ServiceUnavailableException.
func vectorErrorDetail(prefix string, err error) string {
	return prefix + err.Error() + rustfs.VectorServiceUnavailableHint(err)
}
