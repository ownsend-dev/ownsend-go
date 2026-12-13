// Package webhook verifies and decodes the webhooks an Ownsend install posts
// to an app (email and inbound events) and to the owner (alerts).
//
// Each request carries a Ownsend-Signature header,
// "t=<unix seconds>,v1=<hex>[,v1=<hex>]". Each v1 is HMAC-SHA256 over
// "<t>.<raw body>", keyed with one signing secret (the whole "whsec_..."
// string as given), hex encoded. A second v1 is present while a rotated
// secret is still valid. Verify against the raw body, before parsing it.
package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ownsend-dev/ownsend-go"
)

// Request headers of a webhook delivery.
const (
	SignatureHeader  = "Ownsend-Signature"
	EventIDHeader    = "Ownsend-Event-Id"
	DeliveryIDHeader = "Ownsend-Delivery-Id"
)

// DefaultTolerance is how far the signature's timestamp may be from now.
const DefaultTolerance = 5 * time.Minute

// Event types.
const (
	EventEmailSent            = "email.sent"
	EventEmailDelivered       = "email.delivered"
	EventEmailDeliveryDelayed = "email.delivery_delayed"
	EventEmailBounced         = "email.bounced"
	EventEmailComplained      = "email.complained"
	EventEmailFailed          = "email.failed"
	EventEmailSuppressed      = "email.suppressed"
	EventEmailUnknown         = "email.unknown"
	EventInboundReceived      = "inbound.received"
	EventAlertOpened          = "alert.opened"
	EventAlertResolved        = "alert.resolved"
	EventAlertTest            = "alert.test"
)

// Verification errors. Every error Verify returns wraps one of them, or is a
// JSON decoding error for a verified body that is not an event.
var (
	ErrMissingSignature = errors.New("webhook: missing signature header")
	ErrMalformedHeader  = errors.New("webhook: malformed signature header")
	ErrTimestamp        = errors.New("webhook: signature timestamp outside the tolerance")
	ErrNoMatch          = errors.New("webhook: no signature matches")
	ErrNoSecret         = errors.New("webhook: no signing secret given")
)

// Event is the envelope of every webhook. Alert webhooks have no ID or
// APIVersion and carry Text and Content (for Slack and Discord) instead.
type Event struct {
	Type string `json:"type"`
	// ID is the event id, stable across retries: dedupe on it. Empty for
	// alert webhooks; dedupe those on Type plus AlertData().ID.
	ID         string          `json:"id,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	APIVersion string          `json:"api_version,omitempty"`
	Data       json.RawMessage `json:"data"`
	Text       string          `json:"text,omitempty"`
	Content    string          `json:"content,omitempty"`
}

// IsEmail reports whether the event is one of the email.* events.
func (e *Event) IsEmail() bool { return strings.HasPrefix(e.Type, "email.") }

// EmailData is the data of every email.* event: the message and the one
// recipient whose state changed. Truncated is true when the payload was too
// large to deliver and Email and Recipient are empty: read the email with
// Emails.Get instead.
type EmailData struct {
	Email     EmailSummary    `json:"email"`
	Recipient RecipientChange `json:"recipient"`
	Truncated bool            `json:"truncated,omitempty"`
}

// EmailSummary identifies the message of an email event.
type EmailSummary struct {
	ID        string    `json:"id"`
	MessageID string    `json:"message_id"`
	From      string    `json:"from"`
	To        []string  `json:"to"`
	Subject   string    `json:"subject"`
	CreatedAt time.Time `json:"created_at"`
}

// RecipientChange is the recipient whose state changed.
type RecipientChange struct {
	Address  string    `json:"address"`
	Status   string    `json:"status"`
	Terminal bool      `json:"terminal"`
	Reason   string    `json:"reason"`
	At       time.Time `json:"at"`
}

// InboundData is the data of an inbound.received event.
type InboundData struct {
	Inbound ownsend.InboundMessage `json:"inbound"`
}

// AlertData is the data of an alert.* event. alert.test carries only Ownsend.
type AlertData struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Scope      string     `json:"scope"`
	State      string     `json:"state"`
	OpenedAt   *time.Time `json:"opened_at"`
	ResolvedAt *time.Time `json:"resolved_at"`
	Text       string     `json:"text"`
	Link       string     `json:"link"`
	// Ownsend is the host of the install that sent the alert.
	Ownsend string `json:"ownsend"`
}

// EmailData decodes the data of an email.* event.
func (e *Event) EmailData() (*EmailData, error) {
	if !e.IsEmail() {
		return nil, fmt.Errorf("webhook: %q is not an email event", e.Type)
	}
	out := &EmailData{}
	if err := json.Unmarshal(e.Data, out); err != nil {
		return nil, fmt.Errorf("webhook: decoding email data: %w", err)
	}
	return out, nil
}

// InboundData decodes the data of an inbound.received event.
func (e *Event) InboundData() (*InboundData, error) {
	if e.Type != EventInboundReceived {
		return nil, fmt.Errorf("webhook: %q is not an inbound event", e.Type)
	}
	out := &InboundData{}
	if err := json.Unmarshal(e.Data, out); err != nil {
		return nil, fmt.Errorf("webhook: decoding inbound data: %w", err)
	}
	return out, nil
}

// AlertData decodes the data of an alert.* event.
func (e *Event) AlertData() (*AlertData, error) {
	if !strings.HasPrefix(e.Type, "alert.") {
		return nil, fmt.Errorf("webhook: %q is not an alert event", e.Type)
	}
	out := &AlertData{}
	if err := json.Unmarshal(e.Data, out); err != nil {
		return nil, fmt.Errorf("webhook: decoding alert data: %w", err)
	}
	return out, nil
}

// Verifier checks signatures against one or more secrets. The zero value of
// Tolerance means DefaultTolerance; Now defaults to time.Now.
type Verifier struct {
	// Secrets are the signing secrets to accept, such as the current one and
	// the one being rotated out.
	Secrets   []string
	Tolerance time.Duration
	Now       func() time.Time
}

// Verify checks the signature header against payload (the raw request body)
// with the default tolerance and returns the decoded event.
func Verify(payload []byte, signatureHeader, secret string) (*Event, error) {
	return Verifier{Secrets: []string{secret}}.Verify(payload, signatureHeader)
}

// Verify checks the signature header against payload (the raw request body)
// and returns the decoded event. The request is accepted when any v1 value
// matches any secret, compared in constant time, and the timestamp is within
// the tolerance of now in either direction.
func (v Verifier) Verify(payload []byte, signatureHeader string) (*Event, error) {
	if err := v.check(payload, signatureHeader); err != nil {
		return nil, err
	}
	ev := &Event{}
	if err := json.Unmarshal(payload, ev); err != nil {
		return nil, fmt.Errorf("webhook: decoding event: %w", err)
	}
	return ev, nil
}

func (v Verifier) check(payload []byte, header string) error {
	secrets := make([]string, 0, len(v.Secrets))
	for _, s := range v.Secrets {
		if s != "" {
			secrets = append(secrets, s)
		}
	}
	if len(secrets) == 0 {
		return ErrNoSecret
	}
	header = strings.TrimSpace(header)
	if header == "" {
		return ErrMissingSignature
	}
	t, sigs, err := parseHeader(header)
	if err != nil {
		return err
	}
	tol := v.Tolerance
	if tol <= 0 {
		tol = DefaultTolerance
	}
	now := time.Now
	if v.Now != nil {
		now = v.Now
	}
	diff := now().Unix() - t
	if diff < 0 {
		diff = -diff
	}
	// Compared in whole seconds: a Duration built from a huge diff would overflow.
	if diff < 0 || diff > int64(tol/time.Second) {
		return fmt.Errorf("%w: t=%d", ErrTimestamp, t)
	}
	matched := false
	for _, s := range secrets {
		expected := []byte(sign(s, t, payload))
		for _, sig := range sigs {
			// Every pair is compared so the time taken does not depend on which matched.
			if hmac.Equal(expected, []byte(strings.ToLower(sig))) {
				matched = true
			}
		}
	}
	if !matched {
		return ErrNoMatch
	}
	return nil
}

func parseHeader(h string) (int64, []string, error) {
	var (
		t     int64
		haveT bool
		sigs  []string
	)
	for _, part := range strings.Split(h, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, val, ok := strings.Cut(part, "=")
		if !ok {
			return 0, nil, fmt.Errorf("%w: %q has no '='", ErrMalformedHeader, part)
		}
		k, val = strings.TrimSpace(k), strings.TrimSpace(val)
		switch k {
		case "t":
			if haveT {
				return 0, nil, fmt.Errorf("%w: t given twice", ErrMalformedHeader)
			}
			n, err := strconv.ParseInt(val, 10, 64)
			if err != nil || n <= 0 {
				return 0, nil, fmt.Errorf("%w: t is not a unix time", ErrMalformedHeader)
			}
			t, haveT = n, true
		case "v1":
			if val != "" {
				sigs = append(sigs, val)
			}
		}
	}
	if !haveT {
		return 0, nil, fmt.Errorf("%w: no t", ErrMalformedHeader)
	}
	if len(sigs) == 0 {
		return 0, nil, fmt.Errorf("%w: no v1", ErrMalformedHeader)
	}
	return t, sigs, nil
}

func sign(secret string, t int64, payload []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(strconv.FormatInt(t, 10)))
	m.Write([]byte("."))
	m.Write(payload)
	return hex.EncodeToString(m.Sum(nil))
}

// Sign builds a Ownsend-Signature header for payload at time t, with one v1
// per secret, exactly as the server does. It is meant for testing your
// webhook handler.
func Sign(payload []byte, t time.Time, secrets ...string) string {
	ts := t.Unix()
	parts := []string{"t=" + strconv.FormatInt(ts, 10)}
	for _, s := range secrets {
		parts = append(parts, "v1="+sign(s, ts, payload))
	}
	return strings.Join(parts, ",")
}
