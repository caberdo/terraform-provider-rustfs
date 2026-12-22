// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

// s3TablesRegionPattern accepts the characters a SigV4 region and table bucket
// ARN region may carry. Keeping the check local means a malformed
// RUSTFS_REGION becomes a clear diagnostic before a request or ARN comparison.
var s3TablesRegionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// s3TablesSigningRegion selects the s3tables SigV4 signing region from
// RUSTFS_REGION. RustFS 1.1.0 accepts a comma-separated region list and its
// s3tables gateway signs for the server region, so the first trimmed entry
// wins. An unset, empty or blank first entry falls back to us-east-1, matching
// the ServiceClient default and RustFS's own default; the admin client's
// historical us-east-01 is never inherited.
func s3TablesSigningRegion() (string, error) {
	raw := strings.TrimSpace(os.Getenv("RUSTFS_REGION"))
	if raw == "" {
		return rustfs.DefaultServiceSigningRegion, nil
	}
	first := strings.TrimSpace(strings.Split(raw, ",")[0])
	if first == "" {
		return rustfs.DefaultServiceSigningRegion, nil
	}
	if !s3TablesRegionPattern.MatchString(first) {
		return "", fmt.Errorf(
			"invalid RUSTFS_REGION %q: first entry %q must contain only ASCII letters, digits and hyphens and start with a letter or digit",
			raw, first,
		)
	}
	return first, nil
}

// newS3TablesClient builds the provider's S3 Tables control-plane client for
// the selected signing region. Every provider S3Tables call goes through this
// helper so the region selection and ARN region validation stay consistent.
func newS3TablesClient(client *AllClient) (rustfs.S3TablesClient, error) {
	region, err := s3TablesSigningRegion()
	if err != nil {
		return rustfs.S3TablesClient{}, err
	}
	return client.RustClient.S3Tables(rustfs.WithSigningRegion(region)), nil
}
