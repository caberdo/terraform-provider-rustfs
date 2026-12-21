// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// FeatureAccountPermissions is the v4 credential-scoped permission diagnostic
// (POST /rustfs/admin/v4/account/permissions). RustFS 1.1.0 added the route;
// older servers answer 511 Upgrade Required (or 501) for the v4 namespace.
const FeatureAccountPermissions Feature = "account permissions"

func init() {
	registerFeature(FeatureAccountPermissions, featureSpec{
		route:      "POST /rustfs/admin/v4/account/permissions",
		version:    adminVersionV4,
		minVersion: &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"},
	})
}

// AccountPermissionResult is one entry of the permissions response. Decision
// is the server's verdict: "allowed", "denied" or "unknown". Potential is only
// reported for an unknown target and is nil otherwise; the server's own
// advisory meaning is documented by RustFS and never authorizes an operation.
//
// Check accepts the server's "id" field (RustFS calls each requested check by
// its id) as well as "check" for future or compatible servers.
type AccountPermissionResult struct {
	Check     string `json:"check"`
	Decision  string `json:"decision"`
	Potential *bool  `json:"potential,omitempty"`
}

// UnmarshalJSON decodes one result, folding the server's "id" (the check
// identifier), "check" and "name" spellings into Check. A potential value of a
// different JSON shape is ignored here instead of failing the whole response;
// RawJSON on the parent preserves it verbatim.
func (r *AccountPermissionResult) UnmarshalJSON(data []byte) error {
	var raw struct {
		ID        string          `json:"id"`
		Check     string          `json:"check"`
		Name      string          `json:"name"`
		Decision  string          `json:"decision"`
		Potential json.RawMessage `json:"potential"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	check := raw.ID
	if check == "" {
		check = raw.Check
	}
	if check == "" {
		check = raw.Name
	}
	r.Check = check
	r.Decision = raw.Decision
	r.Potential = nil
	if len(raw.Potential) > 0 && string(raw.Potential) != "null" {
		var potential bool
		if err := json.Unmarshal(raw.Potential, &potential); err == nil {
			r.Potential = &potential
		}
	}
	return nil
}

// AccountPermissions is the server's answer to POST
// /rustfs/admin/v4/account/permissions. Results holds each decoded per-check
// verdict in the server's order, and RawJSON keeps the unmodified body.
type AccountPermissions struct {
	Results []AccountPermissionResult `json:"results"`

	RawJSON string `json:"-"`
}

// accountPermissionsBody is the request envelope. The checks are the caller's
// own list, sent verbatim so a server that accepts richer check objects can
// still be addressed through the same field.
type accountPermissionsBody struct {
	Checks []string `json:"checks"`
}

// GetAccountPermissions asks the server what the calling credentials may do
// for each requested check (POST /rustfs/admin/v4/account/permissions).
//
// The route is semantically a read: it uses POST only because the checks live
// in the request body, and it authorizes against the credentials that sign the
// request. The result is advisory and credential-scoped. The route requires
// RustFS 1.1.0 or later; older servers produce an *UnsupportedFeatureError
// naming the v4 route and version. 403/404/409/500 structured API errors stay
// *APIError so a missing object or denied credential is not mistaken for a
// capability gap. POST is not retried.
func (c *RustfsAdmin) GetAccountPermissions(ctx context.Context, checks []string) (AccountPermissions, error) {
	if err := c.CheckFeature(ctx, FeatureAccountPermissions); err != nil {
		return AccountPermissions{}, err
	}
	if checks == nil {
		checks = []string{}
	}

	body, err := json.Marshal(accountPermissionsBody{Checks: checks})
	if err != nil {
		return AccountPermissions{}, err
	}

	headers := http.Header{"Content-Type": []string{"application/json"}}
	_, _, data, err := c.adminV4Request(ctx, http.MethodPost, "account/permissions", body, headers, FeatureAccountPermissions)
	if err != nil {
		return AccountPermissions{}, err
	}

	var result AccountPermissions
	if err := json.Unmarshal(data, &result); err != nil {
		return AccountPermissions{}, fmt.Errorf("decode account permissions: %w", err)
	}
	result.RawJSON = string(data)
	return result, nil
}

// CheckAccountPermissions is an alias for GetAccountPermissions, matching the
// route's check-oriented name.
func (c *RustfsAdmin) CheckAccountPermissions(ctx context.Context, checks []string) (AccountPermissions, error) {
	return c.GetAccountPermissions(ctx, checks)
}
