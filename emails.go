package ownsend

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// IdempotencyKeyHeader and ReplayedHeader are the idempotency headers.
const (
	IdempotencyKeyHeader = "Idempotency-Key"
	ReplayedHeader       = "Idempotent-Replayed"
)

// SendStatusUnknown is SendEmailResponse.Status for HTTP 202: Cloudflare's
// answer was missing or unreadable (no answer within 15 seconds, a 5xx, a
// transport failure or a malformed answer). The outcome is unknown and
// settles later (webhooks, Emails.Get). Do not resend without the same
// idempotency key.
const SendStatusUnknown = "unknown"

// EmailsService is the /emails resource.
type EmailsService struct{ c *Client }

// SendEmailRequest is the body of POST /emails. Empty fields are left out of
// the request. The server validates everything (see the API reference).
type SendEmailRequest struct {
	// From is "Name <local@domain>" or "local@domain", on a domain granted to
	// the app. Optional with a template that has one.
	From string   `json:"from,omitempty"`
	To   []string `json:"to,omitempty"`
	Cc   []string `json:"cc,omitempty"`
	Bcc  []string `json:"bcc,omitempty"`
	// ReplyTo is one address (Ownsend accepts one only). Empty means absent,
	// so a template's reply-to applies; it cannot be cleared from here yet.
	ReplyTo string `json:"reply_to,omitempty"`
	Subject string `json:"subject,omitempty"`
	// HTML and Text are the body parts; an empty string means the part is
	// absent (it is left out of the request). Give at least one, or a Template.
	HTML string `json:"html,omitempty"`
	Text string `json:"text,omitempty"`
	// Headers maps header names to values: X-* headers or ones on
	// Cloudflare's allowlist (In-Reply-To, List-Unsubscribe, ...).
	Headers map[string]string `json:"headers,omitempty"`
	// Attachments are refused in a batch.
	Attachments []Attachment `json:"attachments,omitempty"`
	Tags        []Tag        `json:"tags,omitempty"`
	// ScheduledAt sends the email later: ISO 8601 or words such as
	// "in 10 min" or "tomorrow at 9am ET", at most 30 days ahead.
	ScheduledAt string `json:"scheduled_at,omitempty"`
	// Template sends a published template instead of HTML and Text.
	Template *Template `json:"template,omitempty"`
}

// Attachment is a file attached to an email. Give exactly one of Content (the
// file's bytes, base64-encoded by the SDK) or Path (an https URL Ownsend
// fetches before accepting the email).
type Attachment struct {
	Filename string
	Content  []byte
	Path     string
	// ContentType is optional; ContentID makes the part inline (cid:).
	ContentType string
	ContentID   string
}

type attachmentWire struct {
	Filename    string  `json:"filename"`
	Content     *string `json:"content,omitempty"`
	Path        string  `json:"path,omitempty"`
	ContentType string  `json:"content_type,omitempty"`
	ContentID   string  `json:"content_id,omitempty"`
}

// MarshalJSON encodes Content as standard base64.
func (a Attachment) MarshalJSON() ([]byte, error) {
	w := attachmentWire{Filename: a.Filename, Path: a.Path, ContentType: a.ContentType, ContentID: a.ContentID}
	if a.Content != nil {
		s := base64.StdEncoding.EncodeToString(a.Content)
		w.Content = &s
	}
	return json.Marshal(w)
}

// UnmarshalJSON decodes the wire form, base64 content included.
func (a *Attachment) UnmarshalJSON(b []byte) error {
	var w attachmentWire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*a = Attachment{Filename: w.Filename, Path: w.Path, ContentType: w.ContentType, ContentID: w.ContentID}
	if w.Content != nil {
		c, err := base64.StdEncoding.DecodeString(*w.Content)
		if err != nil {
			return err
		}
		a.Content = c
	}
	return nil
}

// Tag is stored with the message, not sent.
type Tag struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Template names a published template (its tpl_ id or alias) and the values
// for its placeholders (strings or numbers).
type Template struct {
	ID        string         `json:"id"`
	Variables map[string]any `json:"variables,omitempty"`
}

// SendOptions are per-request options for Emails.Send.
type SendOptions struct {
	// IdempotencyKey (1 to 256 characters) makes the send safe to retry:
	// for 24 hours a repeat with the same key and body sends nothing again
	// and answers with Replayed set. A first answer of 202 is replayed as the
	// email's current state, so the replay may be a 200 or an error.
	IdempotencyKey string
}

// SendEmailResponse is the answer to a send.
type SendEmailResponse struct {
	ID string `json:"id"`
	// MessageID is the RFC Message-ID Cloudflare gave the message, for
	// In-Reply-To and References. Empty for scheduled sends, 202 answers and
	// some replays, even with HTTP 200.
	MessageID string `json:"message_id,omitempty"`
	// Status is SendStatusUnknown for a 202 answer, empty otherwise.
	Status string `json:"status,omitempty"`
	// Replayed is true when the server returned a stored answer for the same
	// Idempotency-Key (header Idempotent-Replayed: true).
	Replayed bool `json:"-"`
	// HTTPStatus is 200 or 202.
	HTTPStatus int `json:"-"`
}

// Send sends one email (POST /emails). A 202 answer (Cloudflare's answer
// missing or unreadable) is not an error: it is returned with Status "unknown".
func (s *EmailsService) Send(ctx context.Context, req *SendEmailRequest, opts *SendOptions) (*SendEmailResponse, error) {
	if req == nil {
		req = &SendEmailRequest{}
	}
	r := request{method: http.MethodPost, path: "/emails", body: req}
	if opts != nil && opts.IdempotencyKey != "" {
		r.headers = map[string]string{IdempotencyKeyHeader: opts.IdempotencyKey}
	}
	out := &SendEmailResponse{}
	res, err := s.c.doJSON(ctx, r, out)
	if err != nil {
		return nil, err
	}
	out.HTTPStatus = res.StatusCode
	out.Replayed = isTrue(res.Header.Get(ReplayedHeader))
	return out, nil
}

func isTrue(v string) bool { return strings.EqualFold(strings.TrimSpace(v), "true") }

// Email is GET /emails/{id}. Fields the server adds later are ignored.
// String fields the server sends as null decode to "" (empty means absent).
type Email struct {
	Object  string   `json:"object"`
	ID      string   `json:"id"`
	From    string   `json:"from"`
	To      []string `json:"to"`
	Cc      []string `json:"cc"`
	Bcc     []string `json:"bcc"`
	ReplyTo []string `json:"reply_to"`
	Subject string   `json:"subject"`
	// HTML and Text are nil unless the app retains bodies and the body is
	// still within its retention.
	HTML      *string   `json:"html"`
	Text      *string   `json:"text"`
	CreatedAt time.Time `json:"created_at"`
	// LastEvent is sent, delivery_delayed, delivered, bounced, complained,
	// failed, unknown, scheduled, canceled, or empty (null).
	LastEvent   string     `json:"last_event"`
	ScheduledAt *time.Time `json:"scheduled_at"`
	// Sandbox is true for an email sent with an os_test_ key.
	Sandbox bool         `json:"sandbox"`
	Ownsend EmailOwnsend `json:"ownsend"`
}

// EmailOwnsend is Ownsend's extension to the email object.
type EmailOwnsend struct {
	Status       string           `json:"status"`
	CFMessageID  string           `json:"cf_message_id"`
	RFCMessageID string           `json:"rfc_message_id"`
	Reason       string           `json:"reason"`
	Recipients   []EmailRecipient `json:"recipients"`
}

// EmailRecipient is one recipient's state. Status is accepted, sent,
// deferred, delivered, bounced_soft, bounced_hard, complained, failed,
// rejected, suppressed or unknown.
type EmailRecipient struct {
	Address     string     `json:"address"`
	Field       string     `json:"field"`
	Status      string     `json:"status"`
	Terminal    bool       `json:"terminal"`
	Stale       bool       `json:"stale"`
	Reason      string     `json:"reason"`
	LastEventAt *time.Time `json:"last_event_at"`
}

// Get reads one email the app sent (GET /emails/{id}).
func (s *EmailsService) Get(ctx context.Context, id string) (*Email, error) {
	p, err := pathID(id)
	if err != nil {
		return nil, err
	}
	out := &Email{}
	if _, err := s.c.doJSON(ctx, request{method: http.MethodGet, path: "/emails/" + p}, out); err != nil {
		return nil, err
	}
	return out, nil
}

// EmailRef is the answer to Update and Cancel.
type EmailRef struct {
	Object string `json:"object"`
	ID     string `json:"id"`
}

// Update gives a scheduled email a new time (PATCH /emails/{id}); "now" sends
// it at once.
func (s *EmailsService) Update(ctx context.Context, id, scheduledAt string) (*EmailRef, error) {
	p, err := pathID(id)
	if err != nil {
		return nil, err
	}
	out := &EmailRef{}
	body := struct {
		ScheduledAt string `json:"scheduled_at"`
	}{scheduledAt}
	if _, err := s.c.doJSON(ctx, request{method: http.MethodPatch, path: "/emails/" + p, body: body}, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Cancel cancels a scheduled email (POST /emails/{id}/cancel). Canceling
// again answers the same.
func (s *EmailsService) Cancel(ctx context.Context, id string) (*EmailRef, error) {
	p, err := pathID(id)
	if err != nil {
		return nil, err
	}
	out := &EmailRef{}
	if _, err := s.c.doJSON(ctx, request{method: http.MethodPost, path: "/emails/" + p + "/cancel"}, out); err != nil {
		return nil, err
	}
	return out, nil
}
