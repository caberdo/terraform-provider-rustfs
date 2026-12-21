// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"os"
	"strings"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

// vectorServiceRegion is the SigV4 signing region for S3 Vectors calls. RustFS
// defaults RUSTFS_REGION to us-east-1, and the 1.1.0 s3vectors gateway rejects
// a credential scope whose region differs from the server region. The admin
// client's historical us-east-01 scope is never reused. An empty value lets
// the foundation's ServiceClient select its us-east-1 default.
func vectorServiceRegion() string {
	return strings.TrimSpace(os.Getenv("RUSTFS_REGION"))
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
