// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"encoding/json"
	"errors"
	"strings"
)

// serviceErrorCode returns the structured error code carried by err. Besides
// APIError.Code, RustFS 1.1.0 REST-JSON service gateways (S3 Vectors and S3
// Tables) report the code in the response body's "__type" member, while the
// shared admin JSON error parser only knows the lowercase admin
// {"code","message"} envelope. APIError does not retain response headers, so
// the x-amzn-errortype header is not parsed here; reading the body's "__type"
// keeps the shared parser untouched and still gives callers a real code to
// classify.
func serviceErrorCode(err error) string {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return ""
	}
	if apiErr.Code != "" {
		return apiErr.Code
	}

	var envelope struct {
		Type string `json:"__type"`
		Code string `json:"code"`
	}
	if json.Unmarshal([]byte(apiErr.Raw), &envelope) != nil {
		return ""
	}
	code := envelope.Type
	if code == "" {
		code = envelope.Code
	}
	// AWS REST-JSON errors may qualify the type (for example
	// "com.amazonaws.s3vectors#NotFoundException").
	if i := strings.LastIndex(code, "#"); i >= 0 {
		code = code[i+1:]
	}
	return code
}

// IsServiceErrorCode reports whether err is an *APIError whose structured code
// is one of codes. It understands both APIError.Code and the REST-JSON __type
// member used by RustFS 1.1.0 non-admin service gateways. Like IsAPIErrorCode
// it never matches plain errors by substring.
func IsServiceErrorCode(err error, codes ...string) bool {
	code := serviceErrorCode(err)
	if code == "" {
		return false
	}
	for _, candidate := range codes {
		if code == candidate {
			return true
		}
	}
	return false
}

// IsVectorNotFound reports whether err is the narrow S3 Vectors
// NotFoundException: a structured NotFoundException code on HTTP 404. A plain
// 404 without the structured code or an unrelated error mentioning not found
// is not treated as an absent vector resource.
func IsVectorNotFound(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.StatusCode == 404 && IsServiceErrorCode(err, "NotFoundException")
}

// VectorServiceUnavailableHint returns an operator hint when err is the S3
// Vectors 503 ServiceUnavailableException. The RustFS 1.1.0 gateway answers
// this when RUSTFS_S3VECTORS_ENABLE disables the service or the deployment is
// not ready. Every other error returns an empty string.
func VectorServiceUnavailableHint(err error) string {
	if !IsServiceErrorCode(err, "ServiceUnavailableException") {
		return ""
	}
	return " S3 Vectors is unavailable on this server: the gateway may be disabled " +
		"with RUSTFS_S3VECTORS_ENABLE=false, or the deployment is not ready."
}
