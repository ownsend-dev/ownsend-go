package ownsend

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// InboundStartCursor makes a poller start from the oldest stored message.
const InboundStartCursor = "ic_0"

// InboundService is the /inbound resource: the inbound mail routed to the app.
type InboundService struct{ c *Client }

// ListInboundParams are the query of GET /inbound. Give Before or After, not
// both. Without either the list is newest first.
type ListInboundParams struct {
	// Limit is 1 to 100; 0 leaves the server's default (20).
	Limit int
	// Before pages back, newest first (a next_before value or a cursor).
	Before string
	// After lists oldest first, starting just after this cursor. Keep
	// NextAfter and send it next time to see each message once.
	After string
}

// InboundList is a page of inbound summaries. NextAfter is set when After
// was given (with nothing new it is the cursor sent); NextBefore otherwise,
// when there is more.
type InboundList struct {
	Object     string           `json:"object"`
	HasMore    bool             `json:"has_more"`
	NextBefore string           `json:"next_before,omitempty"`
	NextAfter  string           `json:"next_after,omitempty"`
	Data       []InboundSummary `json:"data"`
}

// InboundSummary is one message in a list.
type InboundSummary struct {
	Object string `json:"object"`
	ID     string `json:"id"`
	// Cursor can be passed as After or Before.
	Cursor     string    `json:"cursor"`
	ReceivedAt time.Time `json:"received_at"`
	// State is stored, webhook_queued, webhook_delivered, webhook_dead or processing.
	State     string          `json:"state"`
	Domain    string          `json:"domain"`
	Envelope  InboundEnvelope `json:"envelope"`
	From      string          `json:"from"`
	Subject   string          `json:"subject"`
	SizeBytes int64           `json:"size_bytes"`
	// Attachments is the number of attachments.
	Attachments int        `json:"attachments"`
	ExpiresAt   *time.Time `json:"expires_at"`
}

// InboundEnvelope is the SMTP sender and recipient.
type InboundEnvelope struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// InboundAddress is a parsed address; Address is lowercased.
type InboundAddress struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// InboundAuth is the SPF, DKIM and DMARC result from Cloudflare's
// Authentication-Results header ("unknown" when absent).
type InboundAuth struct {
	SPF     string              `json:"spf"`
	DKIM    string              `json:"dkim"`
	DMARC   string              `json:"dmarc"`
	Details *InboundAuthDetails `json:"details,omitempty"`
}

// InboundAuthDetails are the identities Cloudflare evaluated. Absent for
// messages stored before the field was added.
type InboundAuthDetails struct {
	SPF *struct {
		Result string `json:"result"`
		Domain string `json:"domain"`
	} `json:"spf,omitempty"`
	DKIM []struct {
		Result   string `json:"result"`
		Domain   string `json:"domain"`
		Selector string `json:"selector"`
	} `json:"dkim,omitempty"`
	DMARC *struct {
		Result     string `json:"result"`
		HeaderFrom string `json:"header_from"`
		Policy     string `json:"policy"`
	} `json:"dmarc,omitempty"`
}

// InboundRule is the domain rule that routed the message to the app.
type InboundRule struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Header is one message header.
type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// InboundAttachment describes one attachment. URL needs the API key (use
// Inbound.Attachment), except in a webhook payload, where it is a signed link
// valid for 15 minutes (or empty when the install has no public host yet).
type InboundAttachment struct {
	N           int    `json:"n"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	ContentID   string `json:"content_id"`
	Related     bool   `json:"related"`
	URL         string `json:"url"`
}

// InboundMessage is GET /inbound/{id}, and data.inbound in an
// inbound.received webhook (where Truncated may be true and Object, State,
// RawURL and ExpiresAt are absent).
type InboundMessage struct {
	Object     string           `json:"object"`
	ID         string           `json:"id"`
	Domain     string           `json:"domain"`
	ReceivedAt time.Time        `json:"received_at"`
	State      string           `json:"state"`
	Envelope   InboundEnvelope  `json:"envelope"`
	From       string           `json:"from"`
	FromAddr   *InboundAddress  `json:"from_addr"`
	ReplyTo    []InboundAddress `json:"reply_to"`
	To         []string         `json:"to"`
	ToAddrs    []InboundAddress `json:"to_addrs"`
	Cc         []string         `json:"cc"`
	CcAddrs    []InboundAddress `json:"cc_addrs"`
	Subject    string           `json:"subject"`
	MessageID  string           `json:"message_id"`
	// Date is the Date header as written.
	Date      string       `json:"date"`
	SizeBytes int64        `json:"size_bytes"`
	Auth      InboundAuth  `json:"auth"`
	Rule      *InboundRule `json:"rule"`
	// Parsed is false when the MIME could not be parsed; Note says why.
	Parsed           bool                `json:"parsed"`
	Note             string              `json:"note"`
	Text             *string             `json:"text"`
	HTML             *string             `json:"html"`
	Truncated        bool                `json:"truncated"`
	Headers          []Header            `json:"headers"`
	HeadersTruncated bool                `json:"headers_truncated"`
	Attachments      []InboundAttachment `json:"attachments"`
	RawURL           string              `json:"raw_url"`
	ExpiresAt        *time.Time          `json:"expires_at"`
}

// List lists the app's inbound messages (GET /inbound). params may be nil.
func (s *InboundService) List(ctx context.Context, params *ListInboundParams) (*InboundList, error) {
	q := url.Values{}
	if params != nil {
		if params.Limit != 0 {
			q.Set("limit", strconv.Itoa(params.Limit))
		}
		if params.Before != "" {
			q.Set("before", params.Before)
		}
		if params.After != "" {
			q.Set("after", params.After)
		}
	}
	out := &InboundList{}
	if _, err := s.c.doJSON(ctx, request{method: http.MethodGet, path: "/inbound", query: q}, out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListAll calls fn for every message that became the app's after the cursor
// after, oldest first, following pages until there are no more. An empty
// after starts from the oldest stored message (InboundStartCursor). limit is
// the page size (0: the server's default).
//
// It returns the cursor to store and pass next time: after the last message
// fn accepted. If fn returns an error, ListAll stops and returns that error
// with the cursor of the last message fn accepted, so nothing is skipped or
// seen twice when polling resumes from it. A canceled ctx is checked before
// each callback and returned the same way, with ctx.Err().
func (s *InboundService) ListAll(ctx context.Context, after string, limit int, fn func(InboundSummary) error) (string, error) {
	if fn == nil {
		return after, errors.New("ownsend: ListAll needs a callback")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cursor := after
	if cursor == "" {
		cursor = InboundStartCursor
	}
	for {
		page, err := s.List(ctx, &ListInboundParams{Limit: limit, After: cursor})
		if err != nil {
			return cursor, err
		}
		for _, item := range page.Data {
			if err := ctx.Err(); err != nil {
				return cursor, err
			}
			if err := fn(item); err != nil {
				return cursor, err
			}
			if item.Cursor != "" {
				cursor = item.Cursor
			}
		}
		if page.NextAfter != "" {
			cursor = page.NextAfter
		}
		if !page.HasMore || len(page.Data) == 0 {
			return cursor, nil
		}
	}
}

// Get reads one inbound message in full (GET /inbound/{id}).
func (s *InboundService) Get(ctx context.Context, id string) (*InboundMessage, error) {
	p, err := pathID(id)
	if err != nil {
		return nil, err
	}
	out := &InboundMessage{}
	if _, err := s.c.doJSON(ctx, request{method: http.MethodGet, path: "/inbound/" + p}, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Raw downloads the original message as message/rfc822 bytes (an .eml file),
// GET /inbound/{id}/raw.
func (s *InboundService) Raw(ctx context.Context, id string) ([]byte, error) {
	p, err := pathID(id)
	if err != nil {
		return nil, err
	}
	_, data, err := s.c.do(ctx, request{method: http.MethodGet, path: "/inbound/" + p + "/raw", accept: "message/rfc822, */*", download: true})
	if err != nil {
		return nil, err
	}
	return data, nil
}

// AttachmentContent is a downloaded inbound attachment.
type AttachmentContent struct {
	// Filename comes from Content-Disposition.
	Filename    string
	ContentType string
	Content     []byte
}

// Attachment downloads attachment n of an inbound message with the API key
// (GET /inbound/{id}/attachments/{n}).
func (s *InboundService) Attachment(ctx context.Context, id string, n int) (*AttachmentContent, error) {
	p, err := pathID(id)
	if err != nil {
		return nil, err
	}
	if n < 0 {
		return nil, errors.New("ownsend: attachment index must be 0 or more")
	}
	res, data, err := s.c.do(ctx, request{method: http.MethodGet, path: "/inbound/" + p + "/attachments/" + strconv.Itoa(n), accept: "*/*", download: true})
	if err != nil {
		return nil, err
	}
	out := &AttachmentContent{ContentType: res.Header.Get("Content-Type"), Content: data}
	if _, params, err := mime.ParseMediaType(res.Header.Get("Content-Disposition")); err == nil {
		out.Filename = params["filename"]
	}
	return out, nil
}
