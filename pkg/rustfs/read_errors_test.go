// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("body read failed") }
func (failingBody) Close() error             { return nil }

type v110RoundTripFunc func(*http.Request) (*http.Response, error)

func (f v110RoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newBodyErrorAdmin(t *testing.T) RustfsAdmin {
	t.Helper()
	httpClient := &http.Client{Transport: v110RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Path, "/healthinfo") {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"version":"refs/tags/1.1.0"}`)),
				Request:    req,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       failingBody{},
			Request:    req,
		}, nil
	})}
	return New(&RustfsAdminConfig{
		Endpoint:         "example.invalid",
		AccessKey:        "a",
		AccessSecret:     "s",
		HTTPClient:       httpClient,
		RetryMaxAttempts: 1,
	})
}

func TestV110BodyReadErrorsAreReturned(t *testing.T) {
	calls := map[string]func(RustfsAdmin) error{
		"bucket etag get": func(c RustfsAdmin) error {
			_, err := c.GetBucketETagAlgorithm(context.Background(), "b")
			return err
		},
		"bucket etag set": func(c RustfsAdmin) error {
			_, err := c.SetBucketETagAlgorithm(context.Background(), "b", "xxh3")
			return err
		},
		"storage units get": func(c RustfsAdmin) error {
			_, err := c.GetStorageUnits(context.Background())
			return err
		},
		"storage units set": func(c RustfsAdmin) error {
			_, err := c.SetStorageUnits(context.Background(), "decimal")
			return err
		},
		"pool status": func(c RustfsAdmin) error {
			_, err := c.GetPoolMaintenanceStatus(context.Background())
			return err
		},
		"pool enter": func(c RustfsAdmin) error {
			_, err := c.EnterPoolMaintenance(context.Background(), PoolMaintenanceEnterRequest{Mode: "expand"})
			return err
		},
		"pool exit": func(c RustfsAdmin) error {
			_, err := c.ExitPoolMaintenance(context.Background(), PoolMaintenanceExitRequest{})
			return err
		},
		"pool config check": func(c RustfsAdmin) error {
			_, err := c.CheckPoolConfig(context.Background(), PoolConfigCheckRequest{})
			return err
		},
		"pool preflight": func(c RustfsAdmin) error {
			_, err := c.PreflightPoolReload(context.Background(), PoolConfigCheckRequest{})
			return err
		},
		"pools reload": func(c RustfsAdmin) error {
			_, err := c.ReloadPools(context.Background(), PoolReloadRequest{})
			return err
		},
		"delete quota": func(c RustfsAdmin) error {
			_, err := c.DeleteQuota(context.Background(), "b")
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call(newBodyErrorAdmin(t))
			if err == nil || !strings.Contains(err.Error(), "body read failed") {
				t.Fatalf("expected body read error, got %v", err)
			}
		})
	}
}
