// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

const (
	// FeatureTierMutationLatest reads the latest active tier mutation
	// (GET /rustfs/admin/v3/tier/{tier}/mutation). RustFS 1.1.0 added the
	// route; the caller needs admin:ListTierAction.
	FeatureTierMutationLatest Feature = "tier mutation latest status"

	// FeatureTierMutationByID reads one tier mutation by id
	// (GET /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}). The caller
	// needs admin:ListTierAction.
	FeatureTierMutationByID Feature = "tier mutation status by id"

	// FeatureTierMutationCancel requests cancellation of one tier mutation
	// (DELETE /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}). The route
	// requires admin:SetTierAction and is a new mutation, so it is not retried.
	FeatureTierMutationCancel Feature = "tier mutation cancellation"
)

func init() {
	minTierMutation := &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"}
	registerFeature(FeatureTierMutationLatest, featureSpec{
		route:      "GET /rustfs/admin/v3/tier/{tier}/mutation",
		minVersion: minTierMutation,
	})
	registerFeature(FeatureTierMutationByID, featureSpec{
		route:      "GET /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}",
		minVersion: minTierMutation,
	})
	registerFeature(FeatureTierMutationCancel, featureSpec{
		route:      "DELETE /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}",
		minVersion: minTierMutation,
	})
}

// TierMutation is the tier mutation status document RustFS 1.1.0 returns from
// the tier mutation routes. The server emits camelCase fields; the decoder
// also accepts snake_case spellings so a payload captured earlier or a
// compatible server still maps onto the typed fields. RawJSON always keeps the
// unmodified response.
//
// ProgressSeq and IdleMillis are pointers so an omitted or null field stays
// absent instead of becoming a fabricated zero; an explicit server zero is a
// non-nil pointer to 0.
type TierMutation struct {
	Present     bool
	MutationID  string
	Tier        string
	Kind        string
	State       string
	ProgressSeq *int64
	IdleMillis  *int64

	RawJSON string
}

// UnmarshalJSON decodes the server's status document, accepting both the
// camelCase field names RustFS 1.1.0 emits and snake_case aliases.
func (m *TierMutation) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}

	*m = TierMutation{
		Present:     true,
		MutationID:  firstJSONString(fields, "mutationId", "mutation_id", "id"),
		Tier:        firstJSONString(fields, "tier", "tierName", "tier_name"),
		Kind:        firstJSONString(fields, "kind", "operation", "op"),
		State:       firstJSONString(fields, "state", "status"),
		ProgressSeq: firstJSONInt64(fields, "progressSeq", "progress_seq"),
		IdleMillis:  firstJSONInt64(fields, "idleMillis", "idle_millis"),
	}
	return nil
}

func firstJSONString(fields map[string]json.RawMessage, names ...string) string {
	for _, name := range names {
		raw, ok := fields[name]
		if !ok || len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var value string
		if err := json.Unmarshal(raw, &value); err == nil {
			return value
		}
	}
	return ""
}

func firstJSONInt64(fields map[string]json.RawMessage, names ...string) *int64 {
	for _, name := range names {
		raw, ok := fields[name]
		if !ok || len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var value int64
		if err := json.Unmarshal(raw, &value); err == nil {
			return &value
		}
		if parsed, err := strconv.ParseInt(string(bytes.Trim(raw, `"`)), 10, 64); err == nil {
			return &parsed
		}
	}
	return nil
}

// GetTierMutation reads the latest active tier mutation for a tier
// (GET /rustfs/admin/v3/tier/{tier}/mutation). A server without a matching
// mutation answers 404 TierMutationNotFound, which stays an *APIError so the
// caller can report a missing mutation instead of an unsupported route.
func (c *RustfsAdmin) GetTierMutation(ctx context.Context, tier string) (TierMutation, error) {
	relPath := "tier/" + url.PathEscape(tier) + "/mutation"
	return c.tierMutationRequest(ctx, http.MethodGet, relPath, FeatureTierMutationLatest)
}

// GetTierMutationByID reads one tier mutation
// (GET /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}).
func (c *RustfsAdmin) GetTierMutationByID(ctx context.Context, tier, mutationID string) (TierMutation, error) {
	relPath := "tier/" + url.PathEscape(tier) + "/mutations/" + url.PathEscape(mutationID)
	return c.tierMutationRequest(ctx, http.MethodGet, relPath, FeatureTierMutationByID)
}

// CancelTierMutation asks RustFS to cancel one tier mutation
// (DELETE /rustfs/admin/v3/tier/{tier}/mutations/{mutation_id}). RustFS
// answers 202 while cancellation is still being processed and 200 once the
// decision is terminal. Cancellation cannot be undone and may interrupt data
// relocation. The request is a new mutation and is never retried.
func (c *RustfsAdmin) CancelTierMutation(ctx context.Context, tier, mutationID string) (TierMutation, error) {
	relPath := "tier/" + url.PathEscape(tier) + "/mutations/" + url.PathEscape(mutationID)
	return c.tierMutationRequest(ctx, http.MethodDelete, relPath, FeatureTierMutationCancel)
}

func (c *RustfsAdmin) tierMutationRequest(ctx context.Context, method, relPath string, feature Feature) (TierMutation, error) {
	if err := c.CheckFeature(ctx, feature); err != nil {
		return TierMutation{}, err
	}

	resp, err := c.doRequest(ctx, RequestData{Method: method, RelPath: relPath})
	if err != nil {
		// Once the version gate has passed, a 404 is a missing mutation even
		// when the server sends no structured error code; it must not be
		// rewritten into an unsupported-feature diagnostic.
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return TierMutation{}, err
		}
		return TierMutation{}, c.featureErrorPreservingCode(ctx, err, feature)
	}
	defer drainClose(resp)

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return TierMutation{}, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return TierMutation{}, nil
	}

	var result TierMutation
	if err := json.Unmarshal(data, &result); err != nil {
		return TierMutation{}, fmt.Errorf("decode tier mutation: %w", err)
	}
	result.RawJSON = string(data)
	return result, nil
}
