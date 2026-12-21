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
	"net/url"
	"strings"
)

const (
	// DefaultServiceSigningRegion is the SigV4 signing region a ServiceClient
	// uses when WithSigningRegion does not select another one. RustFS defaults
	// RUSTFS_REGION to us-east-1, and its S3 Vectors and S3 Tables gateways
	// reject a credential scope region that differs from the server region.
	DefaultServiceSigningRegion = "us-east-1"

	// ServiceS3Vectors is the SigV4 signing service for the S3 Vectors gateway.
	ServiceS3Vectors = "s3vectors"
	// ServiceS3Tables is the SigV4 signing service for the S3 Tables control
	// plane.
	ServiceS3Tables = "s3tables"
	// ServiceS3 is the S3 signing service.
	ServiceS3 = "s3"
	// ServiceS3Express is the S3 Express signing service.
	ServiceS3Express = "s3express"
)

// ServiceOption configures a ServiceClient returned by RustfsAdmin.ForService.
type ServiceOption func(*serviceClientOptions)

type serviceClientOptions struct {
	signingRegion string
}

// WithSigningRegion selects the SigV4 signing region for a ServiceClient.
// An empty region selects DefaultServiceSigningRegion (us-east-1). The admin
// client's historical us-east-01 signing region is never inherited.
func WithSigningRegion(region string) ServiceOption {
	return func(options *serviceClientOptions) {
		options.signingRegion = region
	}
}

// ServiceClient is a thin signed client for services that live outside the
// admin API namespace, such as the RustFS 1.1.0 S3 Vectors (s3vectors) and S3
// Tables (s3tables) gateways. It reuses the transport, credentials, session
// token, user agent, retry policy and APIError parsing of the RustfsAdmin it
// was built from, but signs every request with its own service and region.
//
// Build a ServiceClient with RustfsAdmin.ForService; the zero value is not
// usable. ServiceClient deliberately carries no capability/version logic:
// callers gate the call with RustfsAdmin.CheckFeature first.
type ServiceClient struct {
	admin *RustfsAdmin
	scope signingScope
}

// ForService returns a signed ServiceClient for one non-admin service. The
// signing region defaults to us-east-1 (never the admin scope's us-east-01)
// and can be changed with WithSigningRegion.
func (c RustfsAdmin) ForService(service string, opts ...ServiceOption) ServiceClient {
	options := serviceClientOptions{signingRegion: DefaultServiceSigningRegion}
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}
	region := strings.TrimSpace(options.signingRegion)
	if region == "" {
		region = DefaultServiceSigningRegion
	}
	admin := c
	service = strings.TrimSpace(service)
	return ServiceClient{
		admin: &admin,
		scope: signingScope{
			service:                service,
			region:                 region,
			disableURIPathEscaping: serviceUsesS3PathEscaping(service),
		},
	}
}

// serviceUsesS3PathEscaping reports whether a signing service uses S3's
// single-pass canonical URI instead of the generic SigV4 double-encoding.
// RustFS 1.1.0 verifies s3vectors and s3tables with the generic rule, so they
// take the default (false).
func serviceUsesS3PathEscaping(service string) bool {
	return service == ServiceS3 || service == ServiceS3Express
}

// Service returns the SigV4 signing service the client signs with.
func (c ServiceClient) Service() string {
	return c.scope.service
}

// SigningRegion returns the SigV4 signing region the client signs with.
func (c ServiceClient) SigningRegion() string {
	return c.scope.region
}

// Do sends one signed request against the host root using req.RelPath exactly
// as supplied, so callers control percent-encoding (for example /tags/{arn}
// and /buckets/{arn} path segments). It accepts any 2xx response and returns
// non-2xx answers as *APIError, like the admin client.
func (c ServiceClient) Do(ctx context.Context, request RequestData) (*http.Response, error) {
	if request.Version != "" {
		return nil, fmt.Errorf(
			"ServiceClient targets the host root and does not take an admin API version (got %q)",
			request.Version,
		)
	}
	return c.admin.sendSigned(ctx, request, true, false, c.scope)
}

// GetJSON sends GET /<relPath> on the host root and decodes the JSON response
// into out when out is non-nil. query may be nil. relPath is used verbatim so
// callers can pass pre-escaped path segments.
func (c ServiceClient) GetJSON(ctx context.Context, relPath string, query url.Values, out any) error {
	return c.jsonRequest(ctx, http.MethodGet, relPath, query, nil, out)
}

// PostJSON sends POST /<relPath> with body marshaled as JSON and decodes the
// JSON response into out when out is non-nil. query and body may be nil.
func (c ServiceClient) PostJSON(ctx context.Context, relPath string, query url.Values, body, out any) error {
	return c.jsonRequest(ctx, http.MethodPost, relPath, query, body, out)
}

// PutJSON sends PUT /<relPath> with body marshaled as JSON and decodes the
// JSON response into out when out is non-nil. query and body may be nil.
func (c ServiceClient) PutJSON(ctx context.Context, relPath string, query url.Values, body, out any) error {
	return c.jsonRequest(ctx, http.MethodPut, relPath, query, body, out)
}

// DeleteJSON sends DELETE /<relPath> with body marshaled as JSON when body is
// non-nil and decodes the JSON response into out when out is non-nil. query may
// be nil. Use json.RawMessage to send an already-encoded JSON body.
func (c ServiceClient) DeleteJSON(ctx context.Context, relPath string, query url.Values, body, out any) error {
	return c.jsonRequest(ctx, http.MethodDelete, relPath, query, body, out)
}

func (c ServiceClient) jsonRequest(ctx context.Context, method, relPath string, query url.Values, body, out any) error {
	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request body for %s %s: %w", method, relPath, err)
		}
		payload = encoded
	}

	headers := http.Header{}
	headers.Set("Accept", "application/json")
	if payload != nil {
		headers.Set("Content-Type", "application/json")
	}

	resp, err := c.Do(ctx, RequestData{
		Method:        method,
		RelPath:       relPath,
		QueryValues:   query,
		Content:       payload,
		CustomHeaders: headers,
	})
	if err != nil {
		return err
	}
	defer drainClose(resp)

	if out == nil {
		return nil
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read response body for %s %s: %w", method, relPath, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode response for %s %s: %w", method, relPath, err)
	}
	return nil
}
