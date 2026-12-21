// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

func TestVectorServiceRegion(t *testing.T) {
	t.Setenv("RUSTFS_REGION", " eu-west-1 ")
	if got := vectorServiceRegion(); got != "eu-west-1" {
		t.Errorf("vectorServiceRegion() = %q, want eu-west-1", got)
	}

	client := &AllClient{RustClient: rustfs.New(&rustfs.RustfsAdminConfig{Endpoint: "127.0.0.1:9000"})}
	if got := vectorServiceClient(client).SigningRegion(); got != "eu-west-1" {
		t.Errorf("vectorServiceClient region = %q, want eu-west-1", got)
	}

	t.Setenv("RUSTFS_REGION", "")
	if got := vectorServiceRegion(); got != "" {
		t.Errorf("empty RUSTFS_REGION = %q, want empty so ServiceClient uses its us-east-1 default", got)
	}
	if got := vectorServiceClient(client).SigningRegion(); got != rustfs.DefaultServiceSigningRegion {
		t.Errorf("default vector service region = %q, want %q", got, rustfs.DefaultServiceSigningRegion)
	}
}
