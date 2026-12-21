// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

func TestVectorServiceRegion(t *testing.T) {
	cases := []struct {
		name string
		env  string
		want string
	}{
		{name: "single region is trimmed", env: " eu-west-1 ", want: "eu-west-1"},
		{name: "comma list uses first entry", env: " eu-west-1 , us-east-1 , ap-south-1 ", want: "eu-west-1"},
		{name: "only first entry is validated", env: "eu-central-1,bad region", want: "eu-central-1"},
		{name: "empty defaults to us-east-1", env: "", want: "us-east-1"},
		{name: "whitespace only defaults to us-east-1", env: "   ", want: "us-east-1"},
		{name: "leading comma defaults to us-east-1", env: ",us-east-1", want: "us-east-1"},
		{name: "invalid space falls back to us-east-1", env: "eu west 1", want: "us-east-1"},
		{name: "invalid underscore falls back to us-east-1", env: "eu_west_1", want: "us-east-1"},
		{name: "invalid slash falls back to us-east-1", env: "eu-west-1/evil", want: "us-east-1"},
		{name: "uppercase falls back to us-east-1", env: "EU-WEST-1", want: "us-east-1"},
		{name: "overlong falls back to us-east-1", env: strings.Repeat("a", maxVectorSigningRegionLength+1), want: "us-east-1"},
		{name: "maximum length accepted", env: strings.Repeat("a", maxVectorSigningRegionLength), want: strings.Repeat("a", maxVectorSigningRegionLength)},
		{name: "default region accepted", env: "us-east-1", want: "us-east-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RUSTFS_REGION", tc.env)
			if got := vectorServiceRegion(); got != tc.want {
				t.Errorf("vectorServiceRegion() with %q = %q, want %q", tc.env, got, tc.want)
			}
		})
	}

	t.Run("signing client uses normalized region", func(t *testing.T) {
		client := &AllClient{RustClient: rustfs.New(&rustfs.RustfsAdminConfig{Endpoint: "127.0.0.1:9000"})}

		t.Setenv("RUSTFS_REGION", " eu-west-1 , us-east-1 ")
		if got := vectorServiceClient(client).SigningRegion(); got != "eu-west-1" {
			t.Errorf("vectorServiceClient region = %q, want eu-west-1", got)
		}

		t.Setenv("RUSTFS_REGION", "invalid_region")
		if got := vectorServiceClient(client).SigningRegion(); got != rustfs.DefaultServiceSigningRegion {
			t.Errorf("invalid env vector service region = %q, want %q", got, rustfs.DefaultServiceSigningRegion)
		}

		t.Setenv("RUSTFS_REGION", "")
		if got := vectorServiceClient(client).SigningRegion(); got != rustfs.DefaultServiceSigningRegion {
			t.Errorf("default vector service region = %q, want %q", got, rustfs.DefaultServiceSigningRegion)
		}
	})
}
