package ownsend

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Error names the server returns, plus the two the SDK uses for failures that
// have no server answer (NameApplicationError, NameNetworkError). Match on
// Error.Name; the message is for people.
const (
	NameMissingAPIKey                = "missing_api_key"
	NameInvalidAPIKey                = "invalid_api_key"
	NameInvalidParameter             = "invalid_parameter"
	NameInvalidIdempotencyKey        = "invalid_idempotency_key"
	NameAppPaused                    = "app_paused"
	NameForbiddenSender              = "forbidden_sender"
	NameRecipientNotAllowed          = "recipient_not_allowed"
	NameNotFound                     = "not_found"
	NameInvalidIdempotentRequest     = "invalid_idempotent_request"
	NameConcurrentIdempotentRequests = "concurrent_idempotent_requests"
	NameIdempotentRequestRejected    = "idempotent_request_rejected"
	NameValidationError              = "validation_error"
	NameAllRecipientsSuppressed      = "all_recipients_suppressed"
	NameDailyQuotaExceeded           = "daily_quota_exceeded"
	NameRateLimitExceeded            = "rate_limit_exceeded"
	NameProviderQuotaExceeded        = "provider_quota_exceeded"
	NameProviderError                = "provider_error"
	NameSendingDisabled              = "sending_disabled"
	NameStorageFull                  = "storage_full"
	NameInternalError                = "internal_error"

	// NameApplicationError: the server answered with something that is not
	// Ownsend's error envelope (a proxy page, for example), or a success body
	// that could not be decoded.
	NameApplicationError = "application_error"
	// NameNetworkError: no answer at all (connection refused, DNS, timeout,
	// context canceled). StatusCode is 0.
	NameNetworkError = "network_error"
)

// Error is an API error. Every method of this package returns one for a
// non-2xx answer or a network failure; read it with errors.As:
//
//	var apiErr *ownsend.Error
//	if errors.As(err, &apiErr) && apiErr.Name == ownsend.NameRateLimitExceeded {
//		time.Sleep(apiErr.RetryAfter)
//	}
type Error struct {
	// StatusCode is the HTTP status, or 0 for a network error.
	StatusCode int
	// Name is the machine-readable error name (see the Name* constants).
	Name string
	// Message is the human-readable explanation.
	Message string
	// RequestID is the X-Courier-Request-Id response header, if any. Quote it
	// when reporting a problem.
	RequestID string
	// RetryAfter is the Retry-After response header, or 0 when absent.
	RetryAfter time.Duration
	// Details holds the envelope's optional details object, as sent.
	Details json.RawMessage
	// Err is the underlying error for network and decoding failures.
	Err error
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("ownsend: ")
	if e.StatusCode != 0 {
		b.WriteString(strconv.Itoa(e.StatusCode))
		b.WriteString(" ")
	}
	b.WriteString(e.Name)
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	if e.RequestID != "" {
		b.WriteString(" (request id ")
		b.WriteString(e.RequestID)
		b.WriteString(")")
	}
	return b.String()
}

// Unwrap returns the underlying error of a network or decoding failure, so
// errors.Is(err, context.DeadlineExceeded) works.
func (e *Error) Unwrap() error { return e.Err }

// Retryable reports whether trying the same request again later may succeed:
// network errors, 429 rate limits, concurrent_idempotent_requests and 5xx
// errors other than sending_disabled and storage_full. Retry a send only with
// an idempotency key, or it may be sent twice.
func (e *Error) Retryable() bool {
	switch e.Name {
	case NameNetworkError, NameRateLimitExceeded, NameProviderQuotaExceeded, NameConcurrentIdempotentRequests:
		return true
	case NameSendingDisabled, NameStorageFull, NameDailyQuotaExceeded:
		return false
	}
	return e.StatusCode >= 500
}

type errorEnvelope struct {
	StatusCode int             `json:"statusCode"`
	Name       string          `json:"name"`
	Message    string          `json:"message"`
	Details    json.RawMessage `json:"details"`
}

func errorFromResponse(res *http.Response, body []byte) *Error {
	e := &Error{
		StatusCode: res.StatusCode,
		RequestID:  res.Header.Get(RequestIDHeader),
		RetryAfter: parseRetryAfter(res.Header.Get("Retry-After"), time.Now()),
	}
	var env errorEnvelope
	if err := json.Unmarshal(body, &env); err == nil && env.Name != "" {
		e.Name = env.Name
		e.Message = env.Message
		if len(env.Details) > 0 && string(env.Details) != "null" {
			e.Details = env.Details
		}
		return e
	}
	e.Name = NameApplicationError
	msg := strings.TrimSpace(res.Status)
	if msg == "" {
		msg = fmt.Sprintf("%d %s", res.StatusCode, http.StatusText(res.StatusCode))
	}
	if snippet := strings.TrimSpace(string(body)); snippet != "" {
		if len(snippet) > 200 {
			snippet = snippet[:200] + "…"
		}
		msg += ": " + snippet
	}
	e.Message = msg
	return e
}

// parseRetryAfter reads delta-seconds or an HTTP date; 0 when absent or unreadable.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n < 0 {
			return 0
		}
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d.Round(time.Second)
		}
	}
	return 0
}
