// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// FeatureVersionCheck is the RustFS update-check diagnostic
// (GET /rustfs/admin/v3/version-check). RustFS 1.1.0 added the route; older
// servers answer 501 NotImplemented.
const FeatureVersionCheck Feature = "version check"

func init() {
	registerFeature(FeatureVersionCheck, featureSpec{
		route:      "GET /rustfs/admin/v3/version-check",
		minVersion: &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"},
	})
}

// VersionCheck is the server's answer to GET /rustfs/admin/v3/version-check.
//
// CurrentVersion is the release the server is running. LatestVersion is the
// newest release RustFS knows about and is nil when the server did not report
// one (for example an offline build or a server that cannot reach its update
// source). UpdateAvailable reports whether the server considers a newer release
// available. RawJSON keeps the unmodified response so metadata a future server
// adds stays available without a provider release.
type VersionCheck struct {
	CurrentVersion  string  `json:"current_version"`
	LatestVersion   *string `json:"latest_version"`
	UpdateAvailable bool    `json:"update_available"`

	RawJSON string `json:"-"`
}

// GetVersionCheck reads GET /rustfs/admin/v3/version-check. The route is
// read-only and requires admin:ServerInfo on RustFS 1.1.0 or later. A server
// that predates the route is reported as an *UnsupportedFeatureError naming
// the route, the admin API version and the server version.
func (c *RustfsAdmin) GetVersionCheck(ctx context.Context) (VersionCheck, error) {
	if err := c.CheckFeature(ctx, FeatureVersionCheck); err != nil {
		return VersionCheck{}, err
	}

	reqData := RequestData{
		Method:  http.MethodGet,
		RelPath: "version-check",
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return VersionCheck{}, c.featureErrorPreservingCode(ctx, err, FeatureVersionCheck)
	}
	defer drainClose(resp)

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return VersionCheck{}, err
	}

	var check VersionCheck
	if err := json.Unmarshal(data, &check); err != nil {
		return VersionCheck{}, fmt.Errorf("decode version check: %w", err)
	}
	check.RawJSON = string(data)
	return check, nil
}
