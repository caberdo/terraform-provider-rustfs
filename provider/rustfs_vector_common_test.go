// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

func TestVectorNamePatterns(t *testing.T) {
	bucketCases := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "minimum valid", value: "abc", want: true},
		{name: "hyphenated", value: "vectors-a", want: true},
		{name: "digits at ends", value: "1vector2", want: true},
		{name: "63 characters", value: strings.Repeat("a", 63), want: true},
		{name: "too short", value: "ab"},
		{name: "too long", value: strings.Repeat("a", 64)},
		{name: "leading hyphen", value: "-abc"},
		{name: "trailing hyphen", value: "abc-"},
		{name: "uppercase", value: "Vectors"},
		{name: "underscore", value: "vec_tors"},
		{name: "period not allowed in bucket", value: "vec.tors"},
	}
	for _, tc := range bucketCases {
		t.Run("bucket/"+tc.name, func(t *testing.T) {
			if got := vectorBucketNamePattern.MatchString(tc.value); got != tc.want {
				t.Errorf("vectorBucketNamePattern.MatchString(%q) = %v, want %v", tc.value, got, tc.want)
			}
		})
	}
	indexCases := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "minimum valid", value: "abc", want: true},
		{name: "periods", value: "idx.1", want: true},
		{name: "hyphenated", value: "idx-1", want: true},
		{name: "63 characters", value: strings.Repeat("a", 63), want: true},
		{name: "too short", value: "ab"},
		{name: "too long", value: strings.Repeat("a", 64)},
		{name: "leading period", value: ".idx"},
		{name: "trailing hyphen", value: "idx-"},
		{name: "uppercase", value: "Idx-1"},
	}
	for _, tc := range indexCases {
		t.Run("index/"+tc.name, func(t *testing.T) {
			if got := vectorIndexNamePattern.MatchString(tc.value); got != tc.want {
				t.Errorf("vectorIndexNamePattern.MatchString(%q) = %v, want %v", tc.value, got, tc.want)
			}
		})
	}
}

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
		{name: "leading hyphen falls back to us-east-1", env: "-eu-west-1", want: "us-east-1"},
		{name: "trailing hyphen falls back to us-east-1", env: "eu-west-1-", want: "us-east-1"},
		{name: "single hyphen falls back to us-east-1", env: "-", want: "us-east-1"},
		{name: "hyphens only fall back to us-east-1", env: "--", want: "us-east-1"},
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
