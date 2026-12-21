// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

const (
	adminVersionV3 = "v3"
	adminVersionV4 = "v4"
	// defaultAdminAPIVersion is the admin API version a request without an
	// explicit RequestData.Version uses. It keeps every pre-v4 call byte
	// identical to the URLs the provider emitted before the version parameter
	// existed.
	defaultAdminAPIVersion = adminVersionV3
	// adminBasePath is the path prefix shared by every admin API version.
	adminBasePath = "/rustfs/admin"
	// adminSigningRegion is the credential-scope region for every signed
	// request. RustFS does not validate the scope's region: live probes on
	// 1.0.1, 1.0.2 and 1.0.3 accepted both us-east-01 (this value) and
	// us-east-1 for the /iceberg/v1 table-bucket routes, with the S3 data
	// plane and the admin API behaving the same way. The value stays fixed for
	// every call so existing requests are not re-signed; table_bucket_test.go
	// pins the emitted credential scope.
	adminSigningRegion  = "us-east-01"
	adminSigningService = "s3"
)

// signingScope is the SigV4 credential-scope service and region a request is
// signed with. Admin requests keep the historical us-east-01/s3 scope; service
// clients sign with their own service and region (default us-east-1).
//
// disableURIPathEscaping selects the S3-family single-pass canonical URI. AWS
// SigV4 double-encodes the URI path for every service except S3; RustFS 1.1.0
// verifies its s3vectors and s3tables gateways (and legacy Iceberg routes)
// with the generic double-encoded rule, so those keep the default false.
type signingScope struct {
	service                string
	region                 string
	disableURIPathEscaping bool
}

var adminSigningScope = signingScope{
	service: adminSigningService,
	region:  adminSigningRegion,
	// Admin requests keep the historical signer options byte-for-byte.
}

type RustfsAdminConfig struct {
	AccessKey    string
	AccessSecret string
	// SessionToken is the temporary STS session token paired with AccessKey
	// and AccessSecret. Empty signs with long-lived credentials only.
	SessionToken string
	// Endpoint is the host[:port] the client dials; Ssl selects the transport.
	// A scheme in Endpoint is honoured (http/https selects the transport), so a
	// caller cannot end up at https://https://host. The provider resolves the
	// configured endpoint into both fields and rejects a contradiction before
	// they reach the client.
	Endpoint string
	Ssl      bool
	// HTTPClient, when set, serves every admin request. The provider passes its
	// own client so that both API clients share one transport (proxy settings,
	// timeouts and TLS policy, including the provider's `insecure` attribute).
	// When nil, a default http.Client is used.
	HTTPClient *http.Client
	// UserAgent is sent on every admin request. Empty selects
	// UserAgentForVersion(""), the build-agnostic "dev" identifier.
	UserAgent string
	// RetryMaxAttempts bounds the attempts of a retryable request, including
	// the first one. Zero selects defaultRetryMaxAttempts; 1 disables retries.
	RetryMaxAttempts int
	// RetryBaseDelay is the first backoff step; it doubles per attempt.
	// Zero selects defaultRetryBaseDelay.
	RetryBaseDelay time.Duration
}

type RustfsAdmin struct {
	httpClient         *http.Client
	rootURL            string
	adminBaseURL       string
	configuredEndpoint string
	accessKey          string
	accessSecret       string
	sessionToken       string
	userAgent          string
	retryMaxAttempts   int
	retryBaseDelay     time.Duration
	// versionCache is pointer-held so copying a RustfsAdmin (returned by value
	// from New) shares one mutex-guarded server-version cache instead of
	// copying a mutex. New always initialises it.
	versionCache *serverVersionCache
}

type RequestData struct {
	CustomHeaders http.Header
	QueryValues   url.Values
	RelPath       string // URL path relative to admin API base endpoint
	// Version selects the admin API version the request is sent to. Empty
	// means defaultAdminAPIVersion ("v3"), so existing callers are unchanged;
	// "v4" targets /rustfs/admin/v4/... DoDirectRequest rejects a non-empty
	// value because it always resolves against the host root.
	Version string
	Content []byte
	Method  string
}

// APIError is a structured client error produced from a non-2xx admin/S3
// response. Code and Message are parsed from the S3-style XML (or JSON) error
// body when possible; Raw holds the original response body and is what Error()
// returns, so callers that match on the raw body keep working.
type APIError struct {
	Code       string
	Message    string
	StatusCode int
	Raw        string
}

func (e *APIError) Error() string {
	if e.Raw != "" {
		return e.Raw
	}
	return fmt.Sprintf("status %d: %s: %s", e.StatusCode, e.Code, e.Message)
}

// xmlErrorBody and jsonErrorBody are the parse targets for S3-style and
// admin-style error payloads.
type xmlErrorBody struct {
	XMLName xml.Name `xml:"Error"`
	Code    string   `xml:"Code"`
	Message string   `xml:"Message"`
}

type jsonErrorBody struct {
	Code         string `json:"code"`
	Type         string `json:"__type"`
	Message      string `json:"message"`
	MessageUpper string `json:"Message"`
}

// parseAPIError turns a non-2xx response into an *APIError. XML parsing wins
// (RustFS answers S3-style with <Error><Code>..</Code></Error>); JSON is a
// fallback for admin endpoints that answer with {"code":..,"message":..} and
// for AWS JSON-protocol services such as s3tables that answer with
// {"__type":"..","message":".."}.
func parseAPIError(resp *http.Response, body []byte) *APIError {
	e := &APIError{StatusCode: resp.StatusCode, Raw: string(body)}

	var xe xmlErrorBody
	if err := xml.Unmarshal(body, &xe); err == nil && xe.Code != "" {
		e.Code, e.Message = xe.Code, xe.Message
		return e
	}

	var je jsonErrorBody
	if err := json.Unmarshal(body, &je); err == nil && (je.Code != "" || je.Type != "" || je.Message != "" || je.MessageUpper != "") {
		code := je.Code
		if code == "" {
			code = normalizeJSONErrorType(je.Type)
		}
		message := je.Message
		if message == "" {
			message = je.MessageUpper
		}
		e.Code, e.Message = code, message
	}

	return e
}

// normalizeJSONErrorType strips a namespace prefix from an AWS JSON-protocol
// "__type" value ("com.amazonaws.s3tables#NotFoundException") so callers can
// match the structured code without substring checks.
func normalizeJSONErrorType(value string) string {
	if index := strings.LastIndexAny(value, "#:"); index >= 0 {
		return value[index+1:]
	}
	return value
}

// IsUpgradeRequired reports whether err is the server's answer for an admin v4
// path it does not serve: 511 Upgrade Required with an empty body. The body
// carries no Code, so the status code is the only signal; in particular this is
// not 501, which means the server does not implement the route at all.
func IsUpgradeRequired(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.StatusCode == http.StatusUpgradeRequired
}

// IsAPIErrorCode reports whether err carries one of the given structured error
// codes as a *APIError. It never performs substring matching, so unrelated
// errors containing the code text are not misclassified.
func IsAPIErrorCode(err error, codes ...string) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	for _, c := range codes {
		if apiErr.Code == c {
			return true
		}
	}
	return false
}

func New(config *RustfsAdminConfig) (client RustfsAdmin) {
	client.rootURL = RootURL(config.Endpoint, config.Ssl)
	client.adminBaseURL = client.rootURL + adminBasePath
	client.configuredEndpoint = config.Endpoint
	client.httpClient = config.HTTPClient
	if client.httpClient == nil {
		client.httpClient = &http.Client{}
	}
	client.accessKey = config.AccessKey
	client.accessSecret = config.AccessSecret
	client.sessionToken = config.SessionToken
	client.userAgent = config.UserAgent
	if client.userAgent == "" {
		client.userAgent = UserAgentForVersion("")
	}
	client.retryMaxAttempts = config.RetryMaxAttempts
	if client.retryMaxAttempts <= 0 {
		client.retryMaxAttempts = defaultRetryMaxAttempts
	}
	client.retryBaseDelay = config.RetryBaseDelay
	if client.retryBaseDelay <= 0 {
		client.retryBaseDelay = defaultRetryBaseDelay
	}
	client.versionCache = &serverVersionCache{}
	return
}

// UserAgentForVersion is the User-Agent both API clients identify with, so a
// server operator can tell provider traffic from mc and match a bug report to a
// build: terraform-provider-rustfs/<version> (go1.x; os; arch). version is the
// value goreleaser injects with ldflags and is "dev" for a local build.
func UserAgentForVersion(version string) string {
	if version == "" {
		version = "dev"
	}
	return fmt.Sprintf("terraform-provider-rustfs/%s (%s; %s; %s)",
		version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

// Endpoint returns the endpoint the client was configured with, before the
// scheme is filled in. It is what a caller can compare against configuration.
// It is the one method that takes no context because it reads configuration
// and performs no request.
func (c RustfsAdmin) Endpoint() string {
	return c.configuredEndpoint
}

func (c *RustfsAdmin) doRequest(ctx context.Context, reqData RequestData) (*http.Response, error) {
	return c.send(ctx, reqData, false)
}

// send performs one admin or direct request, retrying a transient answer while
// the request class and the caller's context allow it. The request is rebuilt
// for every attempt from reqData, so the payload is replayed byte for byte.
// Admin requests keep the historical us-east-01/s3 signing scope; direct
// requests target the host root.
func (c *RustfsAdmin) send(ctx context.Context, reqData RequestData, direct bool) (*http.Response, error) {
	return c.sendSigned(ctx, reqData, direct, direct, adminSigningScope)
}

// sendSigned is the shared transport loop for admin/direct requests and
// ServiceClient calls. direct targets the host root instead of the admin API
// base; strictStatus keeps DoDirectRequest's historical 200/204-only success
// (admin and ServiceClient calls accept any 2xx).
func (c *RustfsAdmin) sendSigned(ctx context.Context, reqData RequestData, direct, strictStatus bool, scope signingScope) (res *http.Response, err error) {
	attempts := c.retryMaxAttempts
	if attempts < 1 {
		attempts = 1
	}
	for attempt := 0; ; attempt++ {
		var req *http.Request
		if direct {
			req, err = c.createRootRequest(ctx, reqData, scope)
		} else {
			req, err = c.createAdminRequest(ctx, reqData, scope)
		}
		if err != nil {
			return nil, err
		}

		res, err = c.httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil || !retryableTransportError(err) ||
				!retryableRequest(reqData.Method, reqData.RelPath) || attempt+1 >= attempts {
				return nil, err
			}
			if waitErr := sleepRetry(ctx, c.retryDelay(attempt, nil)); waitErr != nil {
				return nil, waitErr
			}
			continue
		}

		if okSignedStatus(res.StatusCode, direct, strictStatus) {
			return res, nil
		}

		body, _ := io.ReadAll(res.Body)
		delay, hasRetryAfter := retryAfter(res)
		drainClose(res)
		apiErr := parseAPIError(res, body)
		if !retryableStatus(res.StatusCode) && !retryableErrorCode(apiErr) {
			return res, apiErr
		}
		if !retryableRequest(reqData.Method, reqData.RelPath) || attempt+1 >= attempts {
			return res, apiErr
		}
		if !hasRetryAfter {
			delay = c.retryDelay(attempt, nil)
		}
		if waitErr := sleepRetry(ctx, delay); waitErr != nil {
			return nil, waitErr
		}
	}
}

// okSignedStatus reports the statuses each request kind treats as success:
// admin and ServiceClient calls accept any 2xx, DoDirectRequest has always
// required 200 or 204.
func okSignedStatus(status int, direct, strictStatus bool) bool {
	if direct && strictStatus {
		return status == http.StatusOK || status == http.StatusNoContent
	}
	return status <= 299
}

// drainClose discards any unread response body and closes it. Draining keeps the
// underlying connection reusable and both errors are intentionally ignored.
func drainClose(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

// RootURL composes the origin a client dials from an endpoint and the effective
// transport. It is the only URL composer: the provider uses it for the S3
// BaseEndpoint so both clients reach the same origin whatever form the user
// configured. An http/https scheme already present in endpoint selects the
// transport here as well, so a caller that passes a URL is normalized instead
// of producing https://https://host.
func RootURL(endpoint string, secure bool) string {
	if i := strings.Index(endpoint, "://"); i >= 0 {
		switch strings.ToLower(endpoint[:i]) {
		case "http":
			secure = false
		case "https":
			secure = true
		}
		endpoint = endpoint[i+3:]
	}

	scheme := "https"
	if !secure {
		scheme = "http"
	}

	// Strip the default port so the endpoint URL stays canonical.
	if secure && strings.HasSuffix(endpoint, ":443") {
		endpoint = strings.TrimSuffix(endpoint, ":443")
	}
	if !secure && strings.HasSuffix(endpoint, ":80") {
		endpoint = strings.TrimSuffix(endpoint, ":80")
	}

	return scheme + "://" + endpoint
}

// adminURL returns the versioned admin API base a request is sent to. The
// empty version keeps the historical v3 URL. Only v3 and v4 are accepted: the
// provider deliberately models no other namespace.
func (c *RustfsAdmin) adminURL(ctx context.Context, version string) (string, error) {
	switch version {
	case "":
		version = defaultAdminAPIVersion
	case adminVersionV3, adminVersionV4:
	default:
		return "", fmt.Errorf(
			"unsupported admin API version %q: expected %q or %q",
			version, adminVersionV3, adminVersionV4,
		)
	}
	return c.adminBaseURL + "/" + version, nil
}

// createRequest builds one request against the versioned admin API base,
// signed with the historical admin credential scope.
func (c *RustfsAdmin) createRequest(ctx context.Context, request RequestData) (*http.Request, error) {
	return c.createAdminRequest(ctx, request, adminSigningScope)
}

func (c *RustfsAdmin) createAdminRequest(ctx context.Context, request RequestData, scope signingScope) (*http.Request, error) {
	// Initialize a new HTTP request for the method.
	adminURL, err := c.adminURL(ctx, request.Version)
	if err != nil {
		return nil, err
	}
	return c.newSignedRequest(ctx, adminURL+"/"+request.RelPath, request, scope)
}

func queryEncode(values url.Values) string {
	return strings.ReplaceAll(values.Encode(), "+", "%20")
}

// newSignedRequest builds a request against urlStr. RelPath is concatenated
// verbatim by the caller, so pre-escaped path segments (such as the S3 Vectors
// /tags/{resourceArn} routes) reach the wire exactly as the caller encoded them.
func (c *RustfsAdmin) newSignedRequest(ctx context.Context, urlStr string, request RequestData, scope signingScope) (*http.Request, error) {
	// If there are any query values, add them to the end.
	if len(request.QueryValues) > 0 {
		urlStr = urlStr + "?" + queryEncode(request.QueryValues)
	}

	req, err := http.NewRequestWithContext(ctx, request.Method, urlStr, bytes.NewReader(request.Content))
	if err != nil {
		return nil, err
	}
	if length := len(request.Content); length > 0 {
		req.ContentLength = int64(length)
	}
	req.Header.Set("User-Agent", c.userAgent)
	for key, values := range request.CustomHeaders {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	if err := c.signRequest(ctx, req, request.Content, scope); err != nil {
		return nil, err
	}
	return req, nil
}

func (c *RustfsAdmin) signRequest(ctx context.Context, req *http.Request, content []byte, scope signingScope) error {
	sum := sha256.Sum256(content)
	payloadHash := hex.EncodeToString(sum[:])
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	credentials := aws.Credentials{
		AccessKeyID:     c.accessKey,
		SecretAccessKey: c.accessSecret,
		SessionToken:    c.sessionToken,
	}
	signer := v4.NewSigner(func(options *v4.SignerOptions) {
		options.DisableURIPathEscaping = scope.disableURIPathEscaping
	})
	return signer.SignHTTP(ctx, credentials, req, payloadHash, scope.service, scope.region, time.Now().UTC())
}

func (c *RustfsAdmin) DoDirectRequest(ctx context.Context, request RequestData) (*http.Response, error) {
	if request.Version != "" {
		return nil, fmt.Errorf(
			"DoDirectRequest targets the host root and does not take an admin API version (got %q)",
			request.Version,
		)
	}
	return c.send(ctx, request, true)
}

// createRootRequest builds a request against the host root instead of the
// admin API base, for the few routes that live outside it (metrics, health),
// signed with the historical admin scope.
func (c *RustfsAdmin) createRootRequest(ctx context.Context, request RequestData, scope signingScope) (*http.Request, error) {
	return c.newSignedRequest(ctx, c.rootURL+"/"+request.RelPath, request, scope)
}
