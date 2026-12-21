// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import "context"

// featureAvailable reports whether the cached server version is known and at
// least the feature's minVersion. It is stricter than CheckFeature: when the
// server version cannot be determined it returns false instead of making no
// claim, so a caller with an idempotent legacy fallback can choose that
// fallback without sending a request that may fail on an older server.
func (c *RustfsAdmin) featureAvailable(ctx context.Context, feature Feature) bool {
	spec := featureSpecFor(feature)
	if spec.minVersion == nil {
		return true
	}
	version, _, err := c.ServerVersion(ctx)
	if err != nil {
		return false
	}
	if err := c.CheckFeature(ctx, feature); err != nil {
		return false
	}
	return version.AtLeast(*spec.minVersion)
}
