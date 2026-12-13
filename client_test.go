package ownsend

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testKey = "os_test_0123abcd_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ"

// recorded is what the fake server saw.
type recorded struct {
	Method string
	Path   string // escaped path
	Query  string
	Header http.Header
	Body   []byte
}

// reply is what the fake server answers.
type reply struct {
	Status int
	Header map[string]string
	Body   string
}

// fake starts a server that answers each request with the next reply and
// records every request.
func fake(t *testing.T, replies ...reply) (*Client, *[]recorded) {
	t.Helper()
	var reqs []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		reqs = append(reqs, recorded{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: b})
		if len(reqs) > len(replies) {
			t.Errorf("unexpected request %d: %s %s", len(reqs), r.Method, r.URL)
			w.WriteHeader(500)
			return
		}
		rp := replies[len(reqs)-1]
		for k, v := range rp.Header {
			w.Header().Set(k, v)
		}
		if _, ok := rp.Header["Content-Type"]; !ok {
			w.Header().Set("Content-Type", "application/json")
		}
		if rp.Status == 0 {
			rp.Status = 200
		}
		w.WriteHeader(rp.Status)
		io.WriteString(w, rp.Body)
	}))
	t.Cleanup(srv.Close)
	c, err := NewClient(testKey, srv.URL, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return c, &reqs
}

func one(t *testing.T, reqs *[]recorded) recorded {
	t.Helper()
	if len(*reqs) != 1 {
		t.Fatalf("got %d requests, want 1", len(*reqs))
	}
	return (*reqs)[0]
}

// assertCommon checks the headers every request carries.
func assertCommon(t *testing.T, r recorded, method, path string, hasBody bool) {
	t.Helper()
	if r.Method != method {
		t.Errorf("method = %s, want %s", r.Method, method)
	}
	if r.Path != path {
		t.Errorf("path = %s, want %s", r.Path, path)
	}
	if got := r.Header.Get("Authorization"); got != "Bearer "+testKey {
		t.Errorf("Authorization = %q", got)
	}
	if got := r.Header.Get("User-Agent"); got != "ownsend-go/"+Version {
		t.Errorf("User-Agent = %q", got)
	}
	ct := r.Header.Get("Content-Type")
	if hasBody && ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if !hasBody {
		if ct != "" {
			t.Errorf("Content-Type = %q on a request without a body", ct)
		}
		if len(r.Body) != 0 {
			t.Errorf("unexpected body %q", r.Body)
		}
	}
}

// assertJSON compares the body with want, as JSON values (key order free, exact contents).
func assertJSON(t *testing.T, body []byte, want string) {
	t.Helper()
	var got, exp any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("body is not JSON: %v: %s", err, body)
	}
	if err := json.Unmarshal([]byte(want), &exp); err != nil {
		t.Fatalf("bad want: %v", err)
	}
	if !reflect.DeepEqual(got, exp) {
		t.Errorf("body =\n%s\nwant\n%s", body, want)
	}
}

func TestNewClientEnvFallback(t *testing.T) {
	t.Setenv(EnvAPIKey, "cr_live_legacy_key")
	t.Setenv(EnvBaseURL, "https://ownsend.example.com/")
	c, err := NewClient("", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.apiKey != "cr_live_legacy_key" || c.BaseURL() != "https://ownsend.example.com/api" {
		t.Errorf("got key %q base %q", c.apiKey, c.BaseURL())
	}
	// Arguments win over the environment.
	c, err = NewClient("os_live_x", "https://other.example.com/api")
	if err != nil {
		t.Fatal(err)
	}
	if c.apiKey != "os_live_x" || c.BaseURL() != "https://other.example.com/api" {
		t.Errorf("got key %q base %q", c.apiKey, c.BaseURL())
	}
	// WithBaseURL wins too.
	c, err = NewClient("k", "", WithBaseURL("https://third.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL() != "https://third.example.com/api" {
		t.Errorf("WithBaseURL: %q", c.BaseURL())
	}
}

func TestNewClientMissing(t *testing.T) {
	t.Setenv(EnvAPIKey, "")
	t.Setenv(EnvBaseURL, "")
	if _, err := NewClient("", "https://x.example.com"); err == nil || !strings.Contains(err.Error(), EnvAPIKey) {
		t.Errorf("missing key: %v", err)
	}
	if _, err := NewClient("k", ""); err == nil || !strings.Contains(err.Error(), EnvBaseURL) {
		t.Errorf("missing base URL: %v", err)
	}
}

func TestBaseURLNormalisation(t *testing.T) {
	cases := []struct {
		in, want string
		bad      bool
	}{
		{in: "https://ownsend.example.com", want: "https://ownsend.example.com/api"},
		{in: "https://ownsend.example.com/", want: "https://ownsend.example.com/api"},
		{in: "https://ownsend.example.com/api", want: "https://ownsend.example.com/api"},
		{in: "https://ownsend.example.com/api/", want: "https://ownsend.example.com/api"},
		{in: "  https://ownsend.example.com/api//  ", want: "https://ownsend.example.com/api"},
		{in: "https://ownsend.example.com:8443", want: "https://ownsend.example.com:8443/api"},
		{in: "https://example.com/mail/api/", want: "https://example.com/mail/api"},
		{in: "http://localhost:8787", want: "http://localhost:8787/api"},
		{in: "http://127.0.0.1:8787/api/", want: "http://127.0.0.1:8787/api"},
		{in: "http://[::1]:8787", want: "http://[::1]:8787/api"},
		{in: "http://ownsend.example.com", bad: true},
		{in: "ftp://ownsend.example.com", bad: true},
		{in: "ownsend.example.com", bad: true},
		{in: "https://", bad: true},
		{in: "https://user:pw@ownsend.example.com", bad: true},
		{in: "https://ownsend.example.com/api?x=1", bad: true},
		{in: "://bad", bad: true},
	}
	for _, tc := range cases {
		got, err := normalizeBaseURL(tc.in)
		if tc.bad {
			if err == nil {
				t.Errorf("%q: want an error, got %q", tc.in, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%q: got %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
}

func TestUserAgentOption(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		io.WriteString(w, `{"object":"email","id":"em_1"}`)
	}))
	defer srv.Close()
	c, err := NewClient("k", srv.URL, WithUserAgent("myapp/1.2"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Emails.Cancel(context.Background(), "em_1"); err != nil {
		t.Fatal(err)
	}
	if ua != "ownsend-go/"+Version+" myapp/1.2" {
		t.Errorf("User-Agent = %q", ua)
	}
}

func TestRequestsGoUnderAPIPath(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		io.WriteString(w, `{"object":"email","id":"em_1"}`)
	}))
	defer srv.Close()
	for _, base := range []string{srv.URL, srv.URL + "/", srv.URL + "/api", srv.URL + "/api/"} {
		c, err := NewClient("k", base)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Emails.Cancel(context.Background(), "em_1"); err != nil {
			t.Fatal(err)
		}
		if path != "/api/emails/em_1/cancel" {
			t.Errorf("base %q: path = %q", base, path)
		}
	}
}

// --- errors ---

func TestErrorEnvelope(t *testing.T) {
	c, _ := fake(t, reply{Status: 422, Header: map[string]string{"X-Courier-Request-Id": "req_abc"},
		Body: `{"statusCode":422,"name":"validation_error","message":"subject is required."}`})
	_, err := c.Emails.Send(context.Background(), &SendEmailRequest{From: "a@b.c"}, nil)
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("want *Error, got %T %v", err, err)
	}
	if e.StatusCode != 422 || e.Name != NameValidationError || e.Message != "subject is required." || e.RequestID != "req_abc" || e.RetryAfter != 0 {
		t.Errorf("got %+v", e)
	}
	if e.Retryable() {
		t.Error("validation_error must not be retryable")
	}
	if !strings.Contains(e.Error(), "422 validation_error: subject is required.") || !strings.Contains(e.Error(), "req_abc") {
		t.Errorf("Error() = %q", e.Error())
	}
}

func TestErrorRetryAfter(t *testing.T) {
	c, _ := fake(t, reply{Status: 429, Header: map[string]string{"Retry-After": "17", "X-Courier-Request-Id": "req_rl"},
		Body: `{"statusCode":429,"name":"rate_limit_exceeded","message":"This app may send 10 messages per minute. Nothing was sent."}`})
	_, err := c.Batch.Send(context.Background(), []SendEmailRequest{{To: []string{"a@b.c"}}}, nil)
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("want *Error, got %v", err)
	}
	if e.Name != NameRateLimitExceeded || e.RetryAfter != 17*time.Second || e.RequestID != "req_rl" || !e.Retryable() {
		t.Errorf("got %+v", e)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	cases := map[string]time.Duration{
		"":                              0,
		"60":                            time.Minute,
		"0":                             0,
		"-5":                            0,
		"soon":                          0,
		"Sun, 13 Dec 2026 10:00:30 GMT": 30 * time.Second,
		"Sun, 13 Dec 2026 09:00:00 GMT": 0,
	}
	for in, want := range cases {
		if got := parseRetryAfter(in, now); got != want {
			t.Errorf("%q: got %v, want %v", in, got, want)
		}
	}
}

func TestErrorDetails(t *testing.T) {
	c, _ := fake(t, reply{Status: 502, Body: `{"statusCode":502,"name":"provider_error","message":"x","details":{"code":10001}}`})
	_, err := c.Emails.Get(context.Background(), "em_1")
	var e *Error
	if !errors.As(err, &e) || string(e.Details) != `{"code":10001}` || !e.Retryable() {
		t.Errorf("got %+v", e)
	}
}

func TestErrorNonJSON(t *testing.T) {
	c, _ := fake(t, reply{Status: 502, Header: map[string]string{"Content-Type": "text/html"}, Body: "<html>Bad gateway</html>"})
	_, err := c.Emails.Get(context.Background(), "em_1")
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("want *Error, got %v", err)
	}
	if e.StatusCode != 502 || e.Name != NameApplicationError || !strings.Contains(e.Message, "502 Bad Gateway") || !strings.Contains(e.Message, "Bad gateway</html>") {
		t.Errorf("got %+v", e)
	}
}

func TestErrorJSONWithoutName(t *testing.T) {
	c, _ := fake(t, reply{Status: 500, Body: `{"error":"boom"}`})
	_, err := c.Inbound.List(context.Background(), nil)
	var e *Error
	if !errors.As(err, &e) || e.Name != NameApplicationError || e.StatusCode != 500 {
		t.Errorf("got %v", err)
	}
}

func TestErrorUndecodableSuccess(t *testing.T) {
	c, _ := fake(t, reply{Status: 200, Body: `not json`})
	_, err := c.Emails.Get(context.Background(), "em_1")
	var e *Error
	if !errors.As(err, &e) || e.Name != NameApplicationError || e.StatusCode != 200 || e.Err == nil {
		t.Errorf("got %v", err)
	}
}

func TestNetworkError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // nothing listens any more
	c, err := NewClient("k", url)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Emails.Send(context.Background(), &SendEmailRequest{}, nil)
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("want *Error, got %T %v", err, err)
	}
	if e.StatusCode != 0 || e.Name != NameNetworkError || e.Err == nil || !e.Retryable() {
		t.Errorf("got %+v", e)
	}
}

func TestContextCanceled(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-block }))
	defer srv.Close()
	defer close(block)
	c, _ := NewClient("k", srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.Emails.Get(ctx, "em_1")
	var e *Error
	if !errors.As(err, &e) || e.Name != NameNetworkError || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
}

func TestEmptyIDRefused(t *testing.T) {
	c, reqs := fake(t)
	ctx := context.Background()
	if _, err := c.Emails.Get(ctx, ""); err == nil {
		t.Error("Get")
	}
	if _, err := c.Emails.Update(ctx, " ", "now"); err == nil {
		t.Error("Update")
	}
	if _, err := c.Emails.Cancel(ctx, ""); err == nil {
		t.Error("Cancel")
	}
	if _, err := c.Inbound.Get(ctx, ""); err == nil {
		t.Error("Inbound.Get")
	}
	if _, err := c.Inbound.Raw(ctx, ""); err == nil {
		t.Error("Raw")
	}
	if _, err := c.Inbound.Attachment(ctx, "in_1", -1); err == nil {
		t.Error("Attachment")
	}
	if len(*reqs) != 0 {
		t.Errorf("%d requests sent", len(*reqs))
	}
}

func TestErrorRetryable(t *testing.T) {
	cases := []struct {
		e    Error
		want bool
	}{
		{Error{StatusCode: 503, Name: NameSendingDisabled}, false},
		{Error{StatusCode: 503, Name: NameStorageFull}, false},
		{Error{StatusCode: 429, Name: NameDailyQuotaExceeded}, false},
		{Error{StatusCode: 429, Name: NameProviderQuotaExceeded}, true},
		{Error{StatusCode: 409, Name: NameConcurrentIdempotentRequests}, true},
		{Error{StatusCode: 409, Name: NameInvalidIdempotentRequest}, false},
		{Error{StatusCode: 500, Name: NameInternalError}, true},
		{Error{StatusCode: 401, Name: NameInvalidAPIKey}, false},
	}
	for _, tc := range cases {
		if got := tc.e.Retryable(); got != tc.want {
			t.Errorf("%s: got %v", tc.e.Name, got)
		}
	}
}
