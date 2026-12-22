// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"net/http"
	"testing"
)

func TestParseAPIErrorJSONTable(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		wantCode    string
		wantMessage string
	}{
		{
			name:        "AWS JSON __type strips the namespace prefix",
			status:      http.StatusNotFound,
			body:        `{"__type":"com.amazonaws.s3tables#NotFoundException","message":"table bucket not found"}`,
			wantCode:    "NotFoundException",
			wantMessage: "table bucket not found",
		},
		{
			name:        "AWS JSON __type strips a colon namespace",
			status:      http.StatusConflict,
			body:        `{"__type":"s3tables:ConflictException","message":"conflict"}`,
			wantCode:    "ConflictException",
			wantMessage: "conflict",
		},
		{
			name:        "lowercase code stays compatible with admin JSON errors",
			status:      http.StatusInternalServerError,
			body:        `{"code":"internal_error","message":"boom"}`,
			wantCode:    "internal_error",
			wantMessage: "boom",
		},
		{
			name:        "capitalised Message key is decoded case-insensitively",
			status:      http.StatusNotFound,
			body:        `{"__type":"NotFoundException","Message":"missing"}`,
			wantCode:    "NotFoundException",
			wantMessage: "missing",
		},
		{
			name:        "no code keeps the message with an empty code",
			status:      http.StatusBadRequest,
			body:        `{"message":"only a message"}`,
			wantCode:    "",
			wantMessage: "only a message",
		},
		{
			name:        "empty JSON object is backward compatible",
			status:      http.StatusBadRequest,
			body:        `{}`,
			wantCode:    "",
			wantMessage: "",
		},
		{
			name:        "plain text is backward compatible",
			status:      http.StatusForbidden,
			body:        `access denied`,
			wantCode:    "",
			wantMessage: "",
		},
		{
			name:        "lowercase code wins when both code and __type are present",
			status:      http.StatusBadRequest,
			body:        `{"code":"lower_code","__type":"com.amazonaws.s3tables#UpperCode","message":"both"}`,
			wantCode:    "lower_code",
			wantMessage: "both",
		},
		{
			name:        "XML code wins over JSON",
			status:      http.StatusBadRequest,
			body:        `<Error><Code>XmlCode</Code><Message>xml message</Message></Error>`,
			wantCode:    "XmlCode",
			wantMessage: "xml message",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{StatusCode: tc.status}
			apiErr := parseAPIError(resp, []byte(tc.body))
			if apiErr.StatusCode != tc.status {
				t.Errorf("StatusCode = %d, want %d", apiErr.StatusCode, tc.status)
			}
			if apiErr.Code != tc.wantCode {
				t.Errorf("Code = %q, want %q", apiErr.Code, tc.wantCode)
			}
			if apiErr.Message != tc.wantMessage {
				t.Errorf("Message = %q, want %q", apiErr.Message, tc.wantMessage)
			}
			if apiErr.Raw != tc.body {
				t.Errorf("Raw = %q, want the original body %q", apiErr.Raw, tc.body)
			}
			if apiErr.Error() != tc.body {
				t.Errorf("Error() = %q, want the raw body %q", apiErr.Error(), tc.body)
			}
		})
	}
}
