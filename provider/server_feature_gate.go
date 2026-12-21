// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

// serverSupportsFeature reports whether the cached server version is known
// and at least 1.1.0 and CheckFeature accepts the route. A server whose
// version cannot be determined is treated as unsupported so a caller with a
// legacy fallback selects the fallback instead of sending an extra failing
// request.
func serverSupportsFeature(ctx context.Context, client *rustfs.RustfsAdmin, feature rustfs.Feature) bool {
	version, _, err := client.ServerVersion(ctx)
	if err != nil {
		return false
	}
	if err := client.CheckFeature(ctx, feature); err != nil {
		return false
	}
	return version.AtLeast(rustfs.Version{Major: 1, Minor: 1, Patch: 0})
}
