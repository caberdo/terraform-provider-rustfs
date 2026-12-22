// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// FeatureStorageUnits is the deployment-wide storage-unit display preference
// (GET/PUT /rustfs/admin/v3/storage-units), added in RustFS 1.1.0.
const FeatureStorageUnits Feature = "storage units"

// StorageUnits is the deployment-wide storage-unit display preference. RustFS
// accepts binary (the documented default) and decimal, and persists the value
// in the console_storage_units config subsystem.
type StorageUnits struct {
	// Units is the wire field "mode" on the admin API. UnmarshalJSON also
	// accepts the descriptive alias "units" so a proxy or newer server that
	// reports it still decodes.
	Units string `json:"mode"`
}

// UnmarshalJSON accepts either {"mode":"..."} (the RustFS 1.1.0 wire shape) or
// {"units":"..."}.
func (s *StorageUnits) UnmarshalJSON(data []byte) error {
	var wire struct {
		Mode  string `json:"mode"`
		Units string `json:"units"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*s = StorageUnits{Units: wire.Mode}
	if s.Units == "" {
		s.Units = wire.Units
	}
	return nil
}

func init() {
	registerFeature(FeatureStorageUnits, featureSpec{
		route:      "GET/PUT /rustfs/admin/v3/storage-units",
		minVersion: &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"},
	})
}

// GetStorageUnits reads GET /rustfs/admin/v3/storage-units. The server reports
// mode "binary" when no preference has been stored.
func (c *RustfsAdmin) GetStorageUnits(ctx context.Context) (StorageUnits, error) {
	if err := c.CheckFeature(ctx, FeatureStorageUnits); err != nil {
		return StorageUnits{}, err
	}

	resp, err := c.doRequest(ctx, RequestData{
		Method:  http.MethodGet,
		RelPath: "storage-units",
	})
	if err != nil {
		return StorageUnits{}, c.featureErrorPreservingCode(ctx, err, FeatureStorageUnits)
	}
	defer drainClose(resp)

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return StorageUnits{}, fmt.Errorf("read storage units response: %w", err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return StorageUnits{}, nil
	}
	var units StorageUnits
	if err := json.Unmarshal(raw, &units); err != nil {
		return StorageUnits{}, fmt.Errorf("decode storage units: %w", err)
	}
	return units, nil
}

// SetStorageUnits writes PUT /rustfs/admin/v3/storage-units with
// {"mode":"binary|decimal"}. The PUT is an upsert; there is no DELETE route.
func (c *RustfsAdmin) SetStorageUnits(ctx context.Context, units string) (StorageUnits, error) {
	if err := c.CheckFeature(ctx, FeatureStorageUnits); err != nil {
		return StorageUnits{}, err
	}

	body, err := json.Marshal(StorageUnits{Units: units})
	if err != nil {
		return StorageUnits{}, err
	}
	resp, err := c.doRequest(ctx, RequestData{
		Method:  http.MethodPut,
		RelPath: "storage-units",
		Content: body,
	})
	if err != nil {
		return StorageUnits{}, c.featureErrorPreservingCode(ctx, err, FeatureStorageUnits)
	}
	defer drainClose(resp)

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return StorageUnits{}, fmt.Errorf("read storage units update response: %w", err)
	}
	result := StorageUnits{Units: units}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &result); err != nil {
			return StorageUnits{}, fmt.Errorf("decode storage units update: %w", err)
		}
		if result.Units == "" {
			result.Units = units
		}
	}
	return result, nil
}
