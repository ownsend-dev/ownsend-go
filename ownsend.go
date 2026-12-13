// Package ownsend is the official Go client for Ownsend, the self-hosted,
// Resend-compatible transactional email API that runs as a Cloudflare Worker.
//
// Every Ownsend install is its own server, so there is no default base URL:
// pass your install's URL (for example https://ownsend.example.com) and an app
// key, or set OWNSEND_BASE_URL and OWNSEND_API_KEY.
//
//	client, err := ownsend.NewClient("", "") // reads the environment
//	if err != nil { ... }
//	res, err := client.Emails.Send(ctx, &ownsend.SendEmailRequest{
//		From:    "Shop <noreply@mail.example.com>",
//		To:      []string{"ann@example.org"},
//		Subject: "Your receipt",
//		Text:    "Thanks for your order.",
//	}, &ownsend.SendOptions{IdempotencyKey: "order-4821-receipt"})
//
// API errors are returned as *Error; use errors.As to read the name, status
// code, request id and Retry-After. Webhook signatures are verified with the
// webhook subpackage.
//
// The API reference is at https://ownsend.dev/api/.
package ownsend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Version is the version of this SDK, sent in the User-Agent header.
const Version = "0.1.1"

// Environment variables read by NewClient when its arguments are empty.
const (
	EnvAPIKey  = "OWNSEND_API_KEY"
	EnvBaseURL = "OWNSEND_BASE_URL"
)

// Default response size limits. JSON answers and error bodies above
// DefaultMaxResponseBytes, and downloads (Inbound.Raw, Inbound.Attachment)
// above DefaultMaxDownloadBytes, are refused with an application_error.
// The server's message limit is 25 MiB.
const (
	DefaultMaxResponseBytes int64 = 10 << 20
	DefaultMaxDownloadBytes int64 = 64 << 20
)

// RequestIDHeader is the response header that carries the server's request id.
const RequestIDHeader = "X-Courier-Request-Id"

// Client talks to one Ownsend install with one app key. It is safe for
// concurrent use.
type Client struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
	userAgent  string
	maxDown    int64

	// Emails sends, reads, reschedules and cancels emails.
	Emails *EmailsService
	// Batch sends up to 100 emails in one request.
	Batch *BatchService
	// Inbound lists and reads the inbound mail routed to the app.
	Inbound *InboundService
}

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient sets the *http.Client used for requests (timeouts, proxies,
// transports for tests). The default is a client with a 30 second timeout.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithMaxDownloadBytes sets the largest body Inbound.Raw and
// Inbound.Attachment accept (default DefaultMaxDownloadBytes). A larger body
// is an *Error named application_error. Values of 0 or less keep the default.
func WithMaxDownloadBytes(n int64) Option {
	return func(c *Client) {
		if n > 0 {
			c.maxDown = n
		}
	}
}

// WithBaseURL sets the install's base URL, overriding the argument given to
// NewClient and OWNSEND_BASE_URL.
func WithBaseURL(baseURL string) Option {
	return func(c *Client) { c.baseURL = baseURL }
}

// WithUserAgent appends a product token (such as "myapp/1.2") to the
// User-Agent header, after "ownsend-go/<version>".
func WithUserAgent(ua string) Option {
	return func(c *Client) {
		if ua = strings.TrimSpace(ua); ua != "" {
			c.userAgent = "ownsend-go/" + Version + " " + ua
		}
	}
}

// NewClient returns a client for the install at baseURL using apiKey. An empty
// apiKey or baseURL falls back to OWNSEND_API_KEY or OWNSEND_BASE_URL.
//
// The base URL may be given with or without the /api suffix and a trailing
// slash ("https://host", "https://host/", "https://host/api",
// "https://host/api/"). It must be https, except for localhost and 127.0.0.1
// during development. The key's shape is not checked here: os_live_, os_test_
// and the legacy cr_live_ and cr_test_ keys all work, and the server is the
// judge.
func NewClient(apiKey, baseURL string, opts ...Option) (*Client, error) {
	c := &Client{
		apiKey:     apiKey,
		baseURL:    baseURL,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		userAgent:  "ownsend-go/" + Version,
		maxDown:    DefaultMaxDownloadBytes,
	}
	for _, o := range opts {
		o(c)
	}
	if c.apiKey == "" {
		c.apiKey = os.Getenv(EnvAPIKey)
	}
	if c.baseURL == "" {
		c.baseURL = os.Getenv(EnvBaseURL)
	}
	c.apiKey = strings.TrimSpace(c.apiKey)
	if c.apiKey == "" {
		return nil, errors.New("ownsend: missing API key: pass one to NewClient or set " + EnvAPIKey)
	}
	if strings.TrimSpace(c.baseURL) == "" {
		return nil, errors.New("ownsend: missing base URL: pass your install's URL (such as https://ownsend.example.com) to NewClient or set " + EnvBaseURL)
	}
	norm, err := normalizeBaseURL(c.baseURL)
	if err != nil {
		return nil, err
	}
	c.baseURL = norm
	c.Emails = &EmailsService{c: c}
	c.Batch = &BatchService{c: c}
	c.Inbound = &InboundService{c: c}
	return c, nil
}

// BaseURL returns the normalised base URL requests are sent to, ending in /api
// unless another path was given.
func (c *Client) BaseURL() string { return c.baseURL }

func normalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("ownsend: invalid base URL %q: %w", raw, err)
	}
	if u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("ownsend: invalid base URL %q: want an absolute URL such as https://ownsend.example.com", raw)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("ownsend: invalid base URL %q: it must not carry credentials, a query or a fragment", raw)
	}
	if u.Scheme == "http" && !isLocalHost(u.Hostname()) {
		return "", fmt.Errorf("ownsend: invalid base URL %q: must be https (http is accepted only for localhost and 127.0.0.1)", raw)
	}
	path := u.Path
	if path == "" || path == "/" {
		path = "/api"
	}
	path = strings.TrimRight(path, "/")
	return u.Scheme + "://" + u.Host + path, nil
}

func isLocalHost(h string) bool {
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// request is one API call.
type request struct {
	method  string
	path    string // escaped, relative to the base URL, starting with "/"
	query   url.Values
	body    any // marshalled as JSON when non-nil
	headers map[string]string
	accept  string
	// download marks a binary download, read up to the download limit.
	download bool
}

// do sends r and returns the response with its body fully read. A non-2xx
// status is returned as *Error.
func (c *Client) do(ctx context.Context, r request) (*http.Response, []byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	u := c.baseURL + r.path
	if len(r.query) > 0 {
		u += "?" + r.query.Encode()
	}
	var body io.Reader
	if r.body != nil {
		b, err := json.Marshal(r.body)
		if err != nil {
			return nil, nil, fmt.Errorf("ownsend: encoding request: %w", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, u, body)
	if err != nil {
		return nil, nil, fmt.Errorf("ownsend: building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("User-Agent", c.userAgent)
	accept := r.accept
	if accept == "" {
		accept = "application/json"
	}
	req.Header.Set("Accept", accept)
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range r.headers {
		req.Header.Set(k, v)
	}

	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, nil, &Error{Name: NameNetworkError, Message: err.Error(), Err: err}
	}
	defer res.Body.Close()
	limit := DefaultMaxResponseBytes
	ok2xx := res.StatusCode >= 200 && res.StatusCode <= 299
	if r.download && ok2xx {
		limit = c.maxDown
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, nil, &Error{Name: NameNetworkError, Message: "reading response: " + err.Error(), RequestID: res.Header.Get(RequestIDHeader), Err: err}
	}
	if int64(len(data)) > limit {
		return nil, nil, &Error{
			StatusCode: res.StatusCode,
			Name:       NameApplicationError,
			Message:    fmt.Sprintf("response body exceeds the limit of %d bytes", limit),
			RequestID:  res.Header.Get(RequestIDHeader),
		}
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return res, data, errorFromResponse(res, data)
	}
	return res, data, nil
}

// doJSON sends r and decodes a 2xx JSON response into out.
func (c *Client) doJSON(ctx context.Context, r request, out any) (*http.Response, error) {
	res, data, err := c.do(ctx, r)
	if err != nil {
		return res, err
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return res, &Error{
				StatusCode: res.StatusCode,
				Name:       NameApplicationError,
				Message:    fmt.Sprintf("decoding %d response: %v", res.StatusCode, err),
				RequestID:  res.Header.Get(RequestIDHeader),
				Err:        err,
			}
		}
	}
	return res, nil
}

func pathID(id string) (string, error) {
	if strings.TrimSpace(id) == "" {
		return "", errors.New("ownsend: id is required")
	}
	return url.PathEscape(id), nil
}
