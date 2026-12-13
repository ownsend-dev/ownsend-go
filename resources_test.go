package ownsend

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSendFullBody(t *testing.T) {
	c, reqs := fake(t, reply{Status: 200, Header: map[string]string{"X-Ownsend-Request-Id": "req_1"},
		Body: `{"id":"em_01M976F6YNPKKBE4TGS9VW0RTG","message_id":"<x@mail.example.com>"}`})
	res, err := c.Emails.Send(context.Background(), &SendEmailRequest{
		From:    "Shop <noreply@mail.example.com>",
		To:      []string{"ann@example.org"},
		Cc:      []string{"cc@example.org"},
		Bcc:     []string{"bcc1@example.org", "bcc2@example.org"},
		ReplyTo: "support@example.com",
		Subject: "Your receipt",
		HTML:    "<p>Thanks for your order.</p>",
		Text:    "Thanks for your order.",
		Headers: map[string]string{"X-Order": "4821", "List-Unsubscribe": "<mailto:u@example.com>"},
		Attachments: []Attachment{
			{Filename: "receipt.txt", Content: []byte("hello\x00\xff"), ContentType: "text/plain"},
			{Filename: "logo.png", Path: "https://cdn.example.com/logo.png", ContentID: "logo"},
			{Filename: "empty.bin", Content: []byte{}},
		},
		Tags:        []Tag{{Name: "order", Value: "4821"}},
		ScheduledAt: "tomorrow at 9am ET",
	}, &SendOptions{IdempotencyKey: "order-4821-receipt"})
	if err != nil {
		t.Fatal(err)
	}
	r := one(t, reqs)
	assertCommon(t, r, "POST", "/api/emails", true)
	if got := r.Header.Get("Idempotency-Key"); got != "order-4821-receipt" {
		t.Errorf("Idempotency-Key = %q", got)
	}
	if got := r.Header.Get("Accept"); got != "application/json" {
		t.Errorf("Accept = %q", got)
	}
	assertJSON(t, r.Body, `{
		"from": "Shop <noreply@mail.example.com>",
		"to": ["ann@example.org"],
		"cc": ["cc@example.org"],
		"bcc": ["bcc1@example.org", "bcc2@example.org"],
		"reply_to": "support@example.com",
		"subject": "Your receipt",
		"html": "<p>Thanks for your order.</p>",
		"text": "Thanks for your order.",
		"headers": {"X-Order": "4821", "List-Unsubscribe": "<mailto:u@example.com>"},
		"attachments": [
			{"filename": "receipt.txt", "content": "aGVsbG8A/w==", "content_type": "text/plain"},
			{"filename": "logo.png", "path": "https://cdn.example.com/logo.png", "content_id": "logo"},
			{"filename": "empty.bin", "content": ""}
		],
		"tags": [{"name": "order", "value": "4821"}],
		"scheduled_at": "tomorrow at 9am ET"
	}`)
	if res.ID != "em_01M976F6YNPKKBE4TGS9VW0RTG" || res.MessageID != "<x@mail.example.com>" || res.Status != "" || res.Replayed || res.HTTPStatus != 200 {
		t.Errorf("got %+v", res)
	}
}

func TestSendMinimalNoIdempotencyKey(t *testing.T) {
	c, reqs := fake(t, reply{Body: `{"id":"em_1","message_id":"<m@x>"}`})
	if _, err := c.Emails.Send(context.Background(), &SendEmailRequest{From: "a@x.com", To: []string{"b@y.com"}, Subject: "s", Text: "t"}, nil); err != nil {
		t.Fatal(err)
	}
	r := one(t, reqs)
	if _, ok := r.Header["Idempotency-Key"]; ok {
		t.Error("Idempotency-Key sent without one being given")
	}
	assertJSON(t, r.Body, `{"from":"a@x.com","to":["b@y.com"],"subject":"s","text":"t"}`)
}

func TestSendTemplate(t *testing.T) {
	c, reqs := fake(t, reply{Body: `{"id":"em_1","message_id":"<m@x>"}`})
	_, err := c.Emails.Send(context.Background(), &SendEmailRequest{
		To:       []string{"ann@example.org"},
		Template: &Template{ID: "order-confirmation", Variables: map[string]any{"PRODUCT": "Desk lamp", "PRICE": 49}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertJSON(t, one(t, reqs).Body, `{"to":["ann@example.org"],"template":{"id":"order-confirmation","variables":{"PRODUCT":"Desk lamp","PRICE":49}}}`)
}

func TestSend202IsSuccess(t *testing.T) {
	c, _ := fake(t, reply{Status: 202, Body: `{"id":"em_2","status":"unknown"}`})
	res, err := c.Emails.Send(context.Background(), &SendEmailRequest{}, nil)
	if err != nil {
		t.Fatalf("202 must not be an error: %v", err)
	}
	if res.ID != "em_2" || res.Status != SendStatusUnknown || res.HTTPStatus != 202 || res.MessageID != "" {
		t.Errorf("got %+v", res)
	}
}

func TestSendReplayed(t *testing.T) {
	c, _ := fake(t,
		reply{Body: `{"id":"em_3","message_id":"<m@x>"}`, Header: map[string]string{"Idempotent-Replayed": "true"}},
		reply{Body: `{"id":"em_3","message_id":"<m@x>"}`},
	)
	res, err := c.Emails.Send(context.Background(), &SendEmailRequest{}, &SendOptions{IdempotencyKey: "k"})
	if err != nil || !res.Replayed {
		t.Errorf("replayed: %+v %v", res, err)
	}
	res, err = c.Emails.Send(context.Background(), &SendEmailRequest{}, &SendOptions{IdempotencyKey: "k"})
	if err != nil || res.Replayed {
		t.Errorf("fresh: %+v %v", res, err)
	}
}

func TestSendNilRequest(t *testing.T) {
	c, reqs := fake(t, reply{Body: `{"id":"em_1"}`})
	if _, err := c.Emails.Send(context.Background(), nil, nil); err != nil {
		t.Fatal(err)
	}
	assertJSON(t, one(t, reqs).Body, `{}`)
}

func TestGetEmail(t *testing.T) {
	c, reqs := fake(t, reply{Body: `{
		"object": "email", "id": "em_01M976F6YNPKKBE4TGS9VW0RTG",
		"from": "Shop <noreply@mail.example.com>",
		"to": ["ann@example.org"], "cc": [], "bcc": [],
		"reply_to": ["support@example.com"],
		"subject": "Your receipt", "html": null, "text": "Thanks",
		"created_at": "2026-12-06T10:21:04.512Z", "last_event": "delivered", "scheduled_at": null,
		"sandbox": true, "some_future_field": {"x": 1},
		"ownsend": {"status": "sent", "cf_message_id": "cf1", "rfc_message_id": "<r@x>", "reason": null, "extra": 1,
			"recipients": [{"address": "ann@example.org", "field": "to", "status": "delivered", "terminal": true, "stale": false, "reason": null, "last_event_at": "2026-12-06T10:21:09.108Z"}]}
	}`})
	e, err := c.Emails.Get(context.Background(), "em_01M976F6YNPKKBE4TGS9VW0RTG")
	if err != nil {
		t.Fatal(err)
	}
	r := one(t, reqs)
	assertCommon(t, r, "GET", "/api/emails/em_01M976F6YNPKKBE4TGS9VW0RTG", false)
	if r.Header.Get("Accept") != "application/json" {
		t.Errorf("Accept = %q", r.Header.Get("Accept"))
	}
	if e.ID != "em_01M976F6YNPKKBE4TGS9VW0RTG" || e.Object != "email" || e.HTML != nil || e.Text == nil || *e.Text != "Thanks" ||
		!e.Sandbox || e.LastEvent != "delivered" || e.ScheduledAt != nil || len(e.ReplyTo) != 1 || len(e.Cc) != 0 {
		t.Errorf("got %+v", e)
	}
	if !e.CreatedAt.Equal(time.Date(2026, 12, 6, 10, 21, 4, 512e6, time.UTC)) {
		t.Errorf("created_at %v", e.CreatedAt)
	}
	rc := e.Ownsend.Recipients
	if e.Ownsend.Status != "sent" || e.Ownsend.RFCMessageID != "<r@x>" || len(rc) != 1 || rc[0].Status != "delivered" || !rc[0].Terminal || rc[0].LastEventAt == nil {
		t.Errorf("ownsend %+v", e.Ownsend)
	}
}

func TestGetEmailMinimal(t *testing.T) {
	// sandbox absent, reply_to null, last_event null, scheduled.
	c, _ := fake(t, reply{Body: `{"object":"email","id":"em_1","from":"a@x","to":["b@y"],"cc":[],"bcc":[],"reply_to":null,"subject":"s","html":null,"text":null,"created_at":"2026-12-06T10:21:04.512Z","last_event":"scheduled","scheduled_at":"2026-12-07T09:00:00.000Z","ownsend":{"status":"accepted","cf_message_id":null,"rfc_message_id":null,"reason":null,"recipients":[]}}`})
	e, err := c.Emails.Get(context.Background(), "em_1")
	if err != nil {
		t.Fatal(err)
	}
	if e.Sandbox || e.ReplyTo != nil || e.ScheduledAt == nil || e.LastEvent != "scheduled" {
		t.Errorf("got %+v", e)
	}
}

func TestGetEscapesID(t *testing.T) {
	c, reqs := fake(t, reply{Body: `{"object":"email","id":"x"}`})
	if _, err := c.Emails.Get(context.Background(), "a/b?c"); err != nil {
		t.Fatal(err)
	}
	if p := one(t, reqs).Path; p != "/api/emails/a%2Fb%3Fc" {
		t.Errorf("path = %q", p)
	}
}

func TestUpdate(t *testing.T) {
	c, reqs := fake(t, reply{Body: `{"object":"email","id":"em_9"}`})
	ref, err := c.Emails.Update(context.Background(), "em_9", "in 2 hours")
	if err != nil {
		t.Fatal(err)
	}
	r := one(t, reqs)
	assertCommon(t, r, "PATCH", "/api/emails/em_9", true)
	assertJSON(t, r.Body, `{"scheduled_at":"in 2 hours"}`)
	if ref.Object != "email" || ref.ID != "em_9" {
		t.Errorf("got %+v", ref)
	}
}

func TestCancel(t *testing.T) {
	c, reqs := fake(t, reply{Body: `{"object":"email","id":"em_9"}`})
	ref, err := c.Emails.Cancel(context.Background(), "em_9")
	if err != nil {
		t.Fatal(err)
	}
	assertCommon(t, one(t, reqs), "POST", "/api/emails/em_9/cancel", false)
	if ref.ID != "em_9" {
		t.Errorf("got %+v", ref)
	}
}

func TestBatchStrict(t *testing.T) {
	c, reqs := fake(t, reply{Body: `{"data":[{"id":"em_a"},{"id":"em_b"}]}`})
	res, err := c.Batch.Send(context.Background(), []SendEmailRequest{
		{From: "Shop <noreply@mail.example.com>", To: []string{"ann@example.org"}, Subject: "Your receipt", Text: "Thanks"},
		{From: "Shop <noreply@mail.example.com>", To: []string{"bo@example.org"}, Subject: "Your receipt", Text: "Thanks", ScheduledAt: "in 1 hour"},
	}, &BatchOptions{IdempotencyKey: "batch-7", Validation: BatchStrict})
	if err != nil {
		t.Fatal(err)
	}
	r := one(t, reqs)
	assertCommon(t, r, "POST", "/api/emails/batch", true)
	if r.Header.Get("Idempotency-Key") != "batch-7" {
		t.Errorf("Idempotency-Key = %q", r.Header.Get("Idempotency-Key"))
	}
	if r.Header.Get("x-batch-validation") != "strict" {
		t.Errorf("x-batch-validation = %q", r.Header.Get("x-batch-validation"))
	}
	assertJSON(t, r.Body, `[
		{"from":"Shop <noreply@mail.example.com>","to":["ann@example.org"],"subject":"Your receipt","text":"Thanks"},
		{"from":"Shop <noreply@mail.example.com>","to":["bo@example.org"],"subject":"Your receipt","text":"Thanks","scheduled_at":"in 1 hour"}
	]`)
	if len(res.Data) != 2 || res.Data[0].ID != "em_a" || res.Data[1].ID != "em_b" || len(res.Errors) != 0 {
		t.Errorf("got %+v", res)
	}
}

func TestBatchPermissive(t *testing.T) {
	c, reqs := fake(t, reply{Body: `{"data":[{"id":"em_a"}],"errors":[{"index":1,"message":"validation_error: subject is required."}]}`})
	res, err := c.Batch.Send(context.Background(), []SendEmailRequest{{To: []string{"a@x"}}, {To: []string{"b@x"}}}, &BatchOptions{Validation: BatchPermissive})
	if err != nil {
		t.Fatal(err)
	}
	r := one(t, reqs)
	if r.Header.Get("x-batch-validation") != "permissive" {
		t.Errorf("x-batch-validation = %q", r.Header.Get("x-batch-validation"))
	}
	if _, ok := r.Header["Idempotency-Key"]; ok {
		t.Error("Idempotency-Key sent without one being given")
	}
	if len(res.Data) != 1 || len(res.Errors) != 1 || res.Errors[0].Index != 1 || !strings.HasPrefix(res.Errors[0].Message, "validation_error") {
		t.Errorf("got %+v", res)
	}
}

func TestBatchNoOptions(t *testing.T) {
	c, reqs := fake(t, reply{Body: `{"data":[]}`})
	if _, err := c.Batch.Send(context.Background(), nil, nil); err != nil {
		t.Fatal(err)
	}
	r := one(t, reqs)
	if _, ok := r.Header["X-Batch-Validation"]; ok {
		t.Error("x-batch-validation sent without one being given")
	}
	assertJSON(t, r.Body, `[]`)
}

func TestBatchStrictRefusal(t *testing.T) {
	c, _ := fake(t, reply{Status: 422, Body: `{"statusCode":422,"name":"validation_error","message":"emails[1]: subject is required. Nothing in this batch was sent."}`})
	_, err := c.Batch.Send(context.Background(), []SendEmailRequest{{}, {}}, &BatchOptions{Validation: BatchStrict})
	var e *Error
	if !errors.As(err, &e) || e.Name != NameValidationError || !strings.HasPrefix(e.Message, "emails[1]:") {
		t.Errorf("got %v", err)
	}
}

func TestInboundListQuery(t *testing.T) {
	c, reqs := fake(t,
		reply{Body: `{"object":"list","has_more":true,"next_before":"ic_40","data":[]}`},
		reply{Body: `{"object":"list","has_more":false,"next_after":"ic_42","data":[{"object":"inbound","id":"in_01","cursor":"ic_42","received_at":"2026-12-06T11:02:13.004Z","state":"stored","domain":"mail.example.com","envelope":{"from":"bob@example.org","to":"jobs@mail.example.com"},"from":"Bob <bob@example.org>","subject":"Re: invoice March","size_bytes":48213,"attachments":1,"expires_at":"2027-01-05T11:02:13.004Z"}]}`},
		reply{Body: `{"object":"list","has_more":false,"next_before":null,"data":[]}`},
	)
	ctx := context.Background()
	l, err := c.Inbound.List(ctx, &ListInboundParams{Limit: 50, Before: "ic_60"})
	if err != nil {
		t.Fatal(err)
	}
	if !l.HasMore || l.NextBefore != "ic_40" {
		t.Errorf("got %+v", l)
	}
	l, err = c.Inbound.List(ctx, &ListInboundParams{After: "ic_0", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	s := l.Data[0]
	if l.NextAfter != "ic_42" || s.ID != "in_01" || s.Cursor != "ic_42" || s.Attachments != 1 || s.SizeBytes != 48213 || s.Envelope.To != "jobs@mail.example.com" || s.ExpiresAt == nil {
		t.Errorf("got %+v", l)
	}
	if _, err := c.Inbound.List(ctx, nil); err != nil {
		t.Fatal(err)
	}
	rs := *reqs
	assertCommon(t, rs[0], "GET", "/api/inbound", false)
	if rs[0].Query != "before=ic_60&limit=50" {
		t.Errorf("query 1 = %q", rs[0].Query)
	}
	if rs[1].Query != "after=ic_0&limit=100" {
		t.Errorf("query 2 = %q", rs[1].Query)
	}
	if rs[2].Query != "" {
		t.Errorf("query 3 = %q", rs[2].Query)
	}
}

func inboundPage(hasMore bool, next string, cursors ...int) reply {
	items := make([]string, len(cursors))
	for i, n := range cursors {
		items[i] = fmt.Sprintf(`{"object":"inbound","id":"in_%d","cursor":"ic_%d","received_at":"2026-12-06T11:02:13.004Z","state":"stored","domain":"d","envelope":{"from":"a","to":"b"},"from":"a","subject":"s","size_bytes":1,"attachments":0,"expires_at":null}`, n, n)
	}
	return reply{Body: fmt.Sprintf(`{"object":"list","has_more":%v,"next_after":%q,"data":[%s]}`, hasMore, next, strings.Join(items, ","))}
}

func TestInboundListAllThreePages(t *testing.T) {
	c, reqs := fake(t,
		inboundPage(true, "ic_2", 1, 2),
		inboundPage(true, "ic_4", 3, 4),
		inboundPage(false, "ic_5", 5),
	)
	var seen []string
	next, err := c.Inbound.ListAll(context.Background(), "", 2, func(s InboundSummary) error {
		seen = append(seen, s.ID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(seen, ",") != "in_1,in_2,in_3,in_4,in_5" || next != "ic_5" {
		t.Errorf("seen %v next %q", seen, next)
	}
	want := []string{"after=ic_0&limit=2", "after=ic_2&limit=2", "after=ic_4&limit=2"}
	if len(*reqs) != 3 {
		t.Fatalf("%d requests", len(*reqs))
	}
	for i, r := range *reqs {
		assertCommon(t, r, "GET", "/api/inbound", false)
		if r.Query != want[i] {
			t.Errorf("page %d query = %q, want %q", i+1, r.Query, want[i])
		}
	}
}

func TestInboundListAllNothingNew(t *testing.T) {
	c, reqs := fake(t, inboundPage(false, "ic_9"))
	next, err := c.Inbound.ListAll(context.Background(), "ic_9", 0, func(InboundSummary) error { t.Error("called"); return nil })
	if err != nil || next != "ic_9" {
		t.Errorf("next %q err %v", next, err)
	}
	if q := one(t, reqs).Query; q != "after=ic_9" {
		t.Errorf("query %q", q)
	}
}

func TestInboundListAllStopsOnCallbackError(t *testing.T) {
	c, _ := fake(t, inboundPage(true, "ic_2", 1, 2))
	stop := errors.New("stop")
	next, err := c.Inbound.ListAll(context.Background(), "ic_0", 0, func(s InboundSummary) error {
		if s.ID == "in_2" {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || next != "ic_1" {
		t.Errorf("next %q err %v", next, err)
	}
}

func TestInboundListAllAPIError(t *testing.T) {
	c, _ := fake(t, inboundPage(true, "ic_2", 1, 2), reply{Status: 401, Body: `{"statusCode":401,"name":"invalid_api_key","message":"no"}`})
	next, err := c.Inbound.ListAll(context.Background(), "ic_0", 0, func(InboundSummary) error { return nil })
	var e *Error
	if !errors.As(err, &e) || e.Name != NameInvalidAPIKey || next != "ic_2" {
		t.Errorf("next %q err %v", next, err)
	}
}

func TestInboundGet(t *testing.T) {
	c, reqs := fake(t, reply{Body: `{
		"object": "inbound", "id": "in_01M97", "domain": "mail.example.com", "received_at": "2026-12-06T11:02:13.004Z",
		"state": "webhook_delivered", "envelope": { "from": "bob@example.org", "to": "support@mail.example.com" },
		"from": "Bob <bob@example.org>", "from_addr": { "name": "Bob", "address": "bob@example.org" }, "reply_to": [],
		"to": ["support@mail.example.com"], "to_addrs": [{ "name": null, "address": "support@mail.example.com" }], "cc": [], "cc_addrs": [],
		"subject": "Re: invoice March", "message_id": "<abc@example.org>", "date": "Sat, 6 Dec 2026 12:02:10 +0100", "size_bytes": 48213,
		"auth": { "spf": "pass", "dkim": "pass", "dmarc": "fail", "details": {"spf": {"result":"pass","domain":"example.org"}, "dkim": [{"result":"pass","domain":"example.org","selector":"s1"}], "dmarc": {"result":"fail","header_from":"example.org","policy":"reject"}} },
		"rule": { "id": "rl_1", "name": "support" },
		"parsed": true, "note": null,
		"text": "Hi", "html": null,
		"headers": [{ "name": "Received", "value": "x" }], "headers_truncated": false,
		"attachments": [{ "n": 0, "filename": "invoice.pdf", "content_type": "application/pdf", "size": 41200, "content_id": null, "related": false, "url": "https://ownsend.example.com/api/inbound/in_01M97/attachments/0" }],
		"raw_url": "https://ownsend.example.com/api/inbound/in_01M97/raw",
		"expires_at": "2027-01-05T11:02:13.004Z"
	}`})
	m, err := c.Inbound.Get(context.Background(), "in_01M97")
	if err != nil {
		t.Fatal(err)
	}
	assertCommon(t, one(t, reqs), "GET", "/api/inbound/in_01M97", false)
	if m.ID != "in_01M97" || m.FromAddr == nil || m.FromAddr.Address != "bob@example.org" || m.ToAddrs[0].Name != "" || m.Auth.DMARC != "fail" ||
		m.Auth.Details == nil || m.Auth.Details.DKIM[0].Selector != "s1" || m.Rule.Name != "support" || m.Text == nil || m.HTML != nil ||
		len(m.Attachments) != 1 || m.Attachments[0].Size != 41200 || m.RawURL == "" || m.Headers[0].Name != "Received" || m.Date == "" {
		t.Errorf("got %+v", m)
	}
}

func TestInboundRaw(t *testing.T) {
	eml := "From: bob@example.org\r\nSubject: hi\r\n\r\nbody\r\n"
	c, reqs := fake(t, reply{Header: map[string]string{"Content-Type": "message/rfc822"}, Body: eml})
	b, err := c.Inbound.Raw(context.Background(), "in_1")
	if err != nil {
		t.Fatal(err)
	}
	assertCommon(t, one(t, reqs), "GET", "/api/inbound/in_1/raw", false)
	if string(b) != eml {
		t.Errorf("got %q", b)
	}
}

func TestInboundRawNotFound(t *testing.T) {
	c, _ := fake(t, reply{Status: 404, Body: `{"statusCode":404,"name":"not_found","message":"The stored content of this message has expired."}`})
	_, err := c.Inbound.Raw(context.Background(), "in_1")
	var e *Error
	if !errors.As(err, &e) || e.Name != NameNotFound || e.StatusCode != 404 {
		t.Errorf("got %v", err)
	}
}

func TestInboundAttachment(t *testing.T) {
	c, reqs := fake(t, reply{Header: map[string]string{
		"Content-Type":        "application/pdf",
		"Content-Disposition": `attachment; filename="facture_.pdf"; filename*=UTF-8''facture%C3%A9.pdf`,
	}, Body: "%PDF-1.4"})
	a, err := c.Inbound.Attachment(context.Background(), "in_1", 2)
	if err != nil {
		t.Fatal(err)
	}
	assertCommon(t, one(t, reqs), "GET", "/api/inbound/in_1/attachments/2", false)
	if a.Filename != "factureé.pdf" || a.ContentType != "application/pdf" || string(a.Content) != "%PDF-1.4" {
		t.Errorf("got %+v", a)
	}
}

func TestAttachmentJSONRoundTrip(t *testing.T) {
	a := Attachment{Filename: "f", Content: []byte{1, 2, 3}}
	b, err := a.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var back Attachment
	if err := back.UnmarshalJSON(b); err != nil {
		t.Fatal(err)
	}
	if back.Filename != "f" || string(back.Content) != string([]byte{1, 2, 3}) {
		t.Errorf("got %+v", back)
	}
}

func TestInboundListAllFollowsNextAfter(t *testing.T) {
	// next_after is the value the API says to keep; it wins over the last item's cursor.
	c, reqs := fake(t, inboundPage(true, "ic_7", 5), inboundPage(false, "ic_9"))
	next, err := c.Inbound.ListAll(context.Background(), "ic_4", 0, func(InboundSummary) error { return nil })
	if err != nil || next != "ic_9" {
		t.Errorf("next %q err %v", next, err)
	}
	if len(*reqs) != 2 || (*reqs)[1].Query != "after=ic_7" {
		t.Errorf("requests %+v", *reqs)
	}
}

func TestInboundListAllStopsOnCancel(t *testing.T) {
	c, reqs := fake(t, inboundPage(true, "ic_3", 1, 2, 3))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var seen []string
	next, err := c.Inbound.ListAll(ctx, "ic_0", 0, func(s InboundSummary) error {
		seen = append(seen, s.ID)
		if s.ID == "in_2" {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || next != "ic_2" || strings.Join(seen, ",") != "in_1,in_2" {
		t.Errorf("next %q err %v seen %v", next, err, seen)
	}
	if len(*reqs) != 1 {
		t.Errorf("%d requests after cancel", len(*reqs))
	}
}

func TestDownloadLimit(t *testing.T) {
	big := strings.Repeat("x", 1024)
	c, _ := fake(t, reply{Header: map[string]string{"Content-Type": "message/rfc822"}, Body: big},
		reply{Header: map[string]string{"Content-Type": "application/pdf"}, Body: big},
		reply{Header: map[string]string{"Content-Type": "message/rfc822"}, Body: big})
	c.maxDown = 1000
	_, err := c.Inbound.Raw(context.Background(), "in_1")
	var e *Error
	if !errors.As(err, &e) || e.Name != NameApplicationError || !strings.Contains(e.Message, "exceeds the limit of 1000 bytes") || e.StatusCode != 200 {
		t.Errorf("raw: %v", err)
	}
	if _, err := c.Inbound.Attachment(context.Background(), "in_1", 0); !errors.As(err, &e) || e.Name != NameApplicationError {
		t.Errorf("attachment: %v", err)
	}
	c.maxDown = 1024 // exactly at the limit is fine
	if b, err := c.Inbound.Raw(context.Background(), "in_1"); err != nil || len(b) != 1024 {
		t.Errorf("at limit: %d %v", len(b), err)
	}
}

func TestWithMaxDownloadBytes(t *testing.T) {
	c, err := NewClient("k", "https://x.example.com", WithMaxDownloadBytes(5))
	if err != nil || c.maxDown != 5 {
		t.Errorf("got %d %v", c.maxDown, err)
	}
	c, _ = NewClient("k", "https://x.example.com", WithMaxDownloadBytes(0))
	if c.maxDown != DefaultMaxDownloadBytes {
		t.Errorf("default: %d", c.maxDown)
	}
}

func TestJSONResponseLimit(t *testing.T) {
	// A JSON answer over DefaultMaxResponseBytes is refused, even though downloads may be larger.
	body := `{"object":"email","id":"em_1","subject":"` + strings.Repeat("x", int(DefaultMaxResponseBytes)) + `"}`
	c, _ := fake(t, reply{Body: body}, reply{Status: 500, Body: body})
	_, err := c.Emails.Get(context.Background(), "em_1")
	var e *Error
	if !errors.As(err, &e) || e.Name != NameApplicationError || !strings.Contains(e.Message, "exceeds the limit") {
		t.Errorf("success body: %v", err)
	}
	_, err = c.Emails.Get(context.Background(), "em_1")
	if !errors.As(err, &e) || e.Name != NameApplicationError || e.StatusCode != 500 || !strings.Contains(e.Message, "exceeds the limit") {
		t.Errorf("error body: %v", err)
	}
}
