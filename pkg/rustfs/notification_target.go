// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// FeatureNotificationTargetDelete is the canonical notification target delete
// (DELETE /rustfs/admin/v3/target/{target_type}/{target_name}). RustFS 1.1.0
// added the route; older servers only expose the legacy .../reset alias, and
// the provider falls back to it when this feature is unavailable.
const FeatureNotificationTargetDelete Feature = "notification target delete"

func init() {
	registerFeature(FeatureNotificationTargetDelete, featureSpec{
		route:      "DELETE /rustfs/admin/v3/target/{target_type}/{target_name}",
		minVersion: &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"},
	})
}

// NotificationTarget describes an event-notification target as returned by the
// admin list endpoint. Like audit targets, the list response does not echo the
// target configuration (endpoint, credentials, ...) — only identity and runtime
// health metadata, so those config fields must be preserved by the caller
// rather than read back.
type NotificationTarget struct {
	AccountID    string `json:"account_id"`
	Service      string `json:"service"`
	Status       string `json:"status"`
	HealthState  string `json:"health_state"`
	HealthReason string `json:"health_reason"`
	Source       string `json:"source"`
}

// notificationTargetListResponse is the envelope returned by GET target/list.
type notificationTargetListResponse struct {
	NotifyEnabled bool                 `json:"notify_enabled"`
	Endpoints     []NotificationTarget `json:"notification_endpoints"`
}

// notificationTargetSetBody is the request body for PUT target/{type}/{name}.
type notificationTargetSetBody struct {
	KeyValues []TargetKeyValue `json:"key_values"`
}

// ListNotificationTargets lists all configured event-notification targets.
func (c *RustfsAdmin) ListNotificationTargets(ctx context.Context) ([]NotificationTarget, error) {
	reqData := RequestData{
		Method:  "GET",
		RelPath: "target/list",
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return nil, err
	}
	defer drainClose(resp)

	var out notificationTargetListResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Endpoints, nil
}

// SetNotificationTarget adds or edits an event-notification target, sending
// keyValues as the target configuration. The server validates the keys against
// the target type and automatically enables the target.
func (c *RustfsAdmin) SetNotificationTarget(ctx context.Context, targetType, targetName string, keyValues []TargetKeyValue) error {
	body := notificationTargetSetBody{KeyValues: keyValues}
	//#nosec G117 — the marshaled body is the target's own configuration and
	// may contain credentials (for example an amqp URL with an embedded
	// password), which is expected to be transmitted to the admin API; it is
	// never logged by this client.
	bytes, err := json.Marshal(body)
	if err != nil {
		return err
	}
	reqData := RequestData{
		Method:  "PUT",
		RelPath: fmt.Sprintf("target/%s/%s", targetType, targetName),
		Content: bytes,
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return err
	}
	defer drainClose(resp)
	return nil
}

// ResetNotificationTarget removes an event-notification target, reverting it
// to the server default.
//
// RustFS 1.1.0 serves the canonical DELETE target/{type}/{name} route and keeps
// .../reset as an alias to the same handler. On 1.0.x only the legacy reset
// route exists, so the provider sends the canonical delete when the cached
// server version confirms 1.1.0 or later and falls back to .../reset when it
// does not (including when the version cannot be determined). A missing target
// is answered 200 by both spellings; a structured missing-target NotFound from
// the canonical route is also treated as success so destroy stays idempotent.
func (c *RustfsAdmin) ResetNotificationTarget(ctx context.Context, targetType, targetName string) error {
	relPath := fmt.Sprintf("target/%s/%s", url.PathEscape(targetType), url.PathEscape(targetName))

	if c.FeatureAvailable(ctx, FeatureNotificationTargetDelete) {
		resp, err := c.doRequest(ctx, RequestData{Method: http.MethodDelete, RelPath: relPath})
		if err == nil {
			defer drainClose(resp)
			return nil
		}
		mapped := c.featureErrorPreservingCode(ctx, err, FeatureNotificationTargetDelete)
		if !IsUnsupportedFeature(mapped) {
			if isNotificationTargetNotFound(mapped) {
				return nil
			}
			return mapped
		}
		// An unconfirmed route (unknown server version that answers 404/501)
		// falls back to the legacy alias, which is safe on every release.
	}

	reqData := RequestData{
		Method:  http.MethodDelete,
		RelPath: relPath + "/reset",
	}
	resp, err := c.doRequest(ctx, reqData)
	if err != nil {
		return err
	}
	defer drainClose(resp)
	return nil
}

// isNotificationTargetNotFound reports whether err is the canonical delete's
// structured "target does not exist" answer. The canonical route is only
// probed after the 1.1.0 feature gate passes, so a 404 with one of the server's
// missing-target codes still means the destroy goal state is reached.
func isNotificationTargetNotFound(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		return false
	}
	switch apiErr.Code {
	case "NoSuchTarget", "TargetNotFound", "NoSuchNotificationTarget", "XMinioAdminNoSuchTarget", "NoSuchKey", "NotFound":
		return true
	}
	return false
}
