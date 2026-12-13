# ownsend-go

The official Go client for [Ownsend](https://ownsend.dev), the self-hosted, Resend-compatible transactional email API that runs on your own Cloudflare account.

- Send, read, reschedule and cancel emails; send batches.
- Read the inbound mail routed to your app, or poll for new mail after a cursor.
- Verify webhook signatures and decode events.
- Standard library only. Go 1.22 or later.

API reference: <https://ownsend.dev/api/>

## Install

```sh
go get github.com/ownsend-dev/ownsend-go
```

```go
import "github.com/ownsend-dev/ownsend-go"
```

This version needs Ownsend 0.1.36 or later: on an older install `Error.RequestID` is empty and `webhook.SignatureHeader` names a header that install does not send, because both headers were renamed then, as was the `ownsend` object of an email (`Email.Ownsend`, `courier` before).

## Quick start

Every Ownsend install is its own server, so there is no default base URL: give the client your install's URL and an app key from the dashboard.

```go
client, err := ownsend.NewClient("os_live_…", "https://ownsend.example.com")
if err != nil {
	log.Fatal(err)
}

res, err := client.Emails.Send(ctx, &ownsend.SendEmailRequest{
	From:    "Shop <noreply@mail.example.com>",
	To:      []string{"ann@example.org"},
	Subject: "Your receipt",
	HTML:    "<p>Thanks for your order.</p>",
	Text:    "Thanks for your order.",
}, &ownsend.SendOptions{IdempotencyKey: "order-4821-receipt"})
if err != nil {
	log.Fatal(err)
}
fmt.Println(res.ID, res.MessageID)
```

With empty arguments, `NewClient` reads `OWNSEND_API_KEY` and `OWNSEND_BASE_URL`:

```go
client, err := ownsend.NewClient("", "")
```

The base URL may be written with or without `/api` and a trailing slash: `https://ownsend.example.com`, `https://ownsend.example.com/`, `https://ownsend.example.com/api` and `https://ownsend.example.com/api/` are the same. It must be https; plain http is accepted only for `localhost` and `127.0.0.1` during development.

Options:

```go
client, err := ownsend.NewClient(key, baseURL,
	ownsend.WithHTTPClient(&http.Client{Timeout: 20 * time.Second}), // default: 30 s timeout
	ownsend.WithUserAgent("myapp/1.2"),                             // sent after ownsend-go/<version>
)
```

Response bodies are capped: JSON answers and error bodies at 10 MiB, downloads (`Inbound.Raw`, `Inbound.Attachment`) at 64 MiB by default, or the value of `ownsend.WithMaxDownloadBytes(n)`. A larger body is an `*ownsend.Error` named `application_error`.

### Keys

- `os_live_…` keys send for real.
- `os_test_…` keys are sandbox keys: every check runs as for a live key, the email is recorded and webhooks fire, but nothing is handed to Cloudflare and nobody receives it. `Emails.Get` answers `Sandbox: true`. Use them for staging and CI.
- Keys created before Ownsend 0.1.35 start `cr_live_` or `cr_test_` and keep working unchanged.

The SDK does not check the key's shape; the server does.

## Emails

### Send

```go
res, err := client.Emails.Send(ctx, &ownsend.SendEmailRequest{
	From:    "Shop <noreply@mail.example.com>",
	To:      []string{"ann@example.org"},
	Cc:      []string{"accounts@example.org"},
	ReplyTo: "support@example.com", // one address
	Subject: "Your invoice",
	Text:    "Attached.",
	Headers: map[string]string{"X-Order": "4821"},
	Tags:    []ownsend.Tag{{Name: "order", Value: "4821"}},
	Attachments: []ownsend.Attachment{
		{Filename: "invoice.pdf", Content: pdfBytes, ContentType: "application/pdf"}, // base64-encoded by the SDK
		{Filename: "terms.pdf", Path: "https://cdn.example.com/terms.pdf"},          // fetched by Ownsend
	},
}, nil)
```

An answer is one of:

- HTTP 200: `res.ID`, and usually `res.MessageID` (the RFC Message-ID, for `In-Reply-To` in later mail). Scheduled sends and some replays return only the id, so `MessageID` may be empty.
- HTTP 202: `res.Status == ownsend.SendStatusUnknown`. Cloudflare's answer was missing or unreadable (no answer within 15 seconds, a Cloudflare 5xx, a transport failure or a malformed answer); the outcome is unknown and settles later (webhooks, `Emails.Get`). This is not an error. Do not resend it without the same idempotency key.

`res.Replayed` is true when the server returned the stored answer for an Idempotency-Key it had already seen.

### Send a template

```go
res, err := client.Emails.Send(ctx, &ownsend.SendEmailRequest{
	To: []string{"ann@example.org"},
	Template: &ownsend.Template{
		ID:        "order-confirmation", // tpl_… id or alias
		Variables: map[string]any{"PRODUCT": "Desk lamp", "PRICE": 49},
	},
}, nil)
```

### Schedule, reschedule, cancel

```go
res, err := client.Emails.Send(ctx, &ownsend.SendEmailRequest{
	From: "Shop <noreply@mail.example.com>", To: []string{"ann@example.org"},
	Subject: "Your trial ends tomorrow", Text: "…",
	ScheduledAt: "tomorrow at 9am ET", // or ISO 8601; at most 30 days ahead
}, nil)

_, err = client.Emails.Update(ctx, res.ID, "in 2 hours") // "now" sends it at once
_, err = client.Emails.Cancel(ctx, res.ID)
```

### Get

```go
email, err := client.Emails.Get(ctx, "em_01M976F6YNPKKBE4TGS9VW0RTG")
fmt.Println(email.LastEvent, email.Ownsend.Status)
for _, r := range email.Ownsend.Recipients {
	fmt.Println(r.Address, r.Status, r.Terminal)
}
```

`HTML` and `Text` are nil unless the app retains bodies and the body is still within its retention.

## Batch

Up to 100 emails in one request, without attachments. Ids come back in request order.

```go
res, err := client.Batch.Send(ctx, []ownsend.SendEmailRequest{
	{From: "Shop <noreply@mail.example.com>", To: []string{"ann@example.org"}, Subject: "Your receipt", Text: "Thanks"},
	{From: "Shop <noreply@mail.example.com>", To: []string{"bo@example.org"}, Subject: "Your receipt", Text: "Thanks"},
}, &ownsend.BatchOptions{
	IdempotencyKey: "receipts-2026-12-13",
	Validation:     ownsend.BatchPermissive, // or ownsend.BatchStrict (the server's default)
})
for _, e := range res.Data {
	fmt.Println(e.ID)
}
for _, e := range res.Errors { // permissive only
	fmt.Println(e.Index, e.Message)
}
```

Strict: one refused email refuses the whole batch with that email's error (its message starts `emails[i]:`) and nothing is sent. Permissive: the emails that pass are sent and the others are listed in `Errors`.

## Inbound

Mail that a domain rule routes to your app can be read with the app's key, for as long as it is stored (30 days by default).

```go
list, err := client.Inbound.List(ctx, &ownsend.ListInboundParams{Limit: 20}) // newest first
msg, err := client.Inbound.Get(ctx, list.Data[0].ID)                         // the whole parsed message
eml, err := client.Inbound.Raw(ctx, msg.ID)                                   // message/rfc822 bytes
att, err := client.Inbound.Attachment(ctx, msg.ID, 0)                         // att.Filename, att.ContentType, att.Content
```

`ListInboundParams` takes `Before` (page back, newest first) or `After` (oldest first, just after a cursor), not both, and `Limit` from 1 to 100.

### Polling for new mail

No read state is kept on the server: you keep a cursor. `ListAll` walks every message after a cursor, oldest first, across pages, and returns the cursor to store for next time. An empty cursor starts from the oldest stored message.

```go
cursor := loadCursor() // "" the first time
next, err := client.Inbound.ListAll(ctx, cursor, 100, func(s ownsend.InboundSummary) error {
	msg, err := client.Inbound.Get(ctx, s.ID)
	if err != nil {
		return err
	}
	return handle(msg)
})
saveCursor(next) // also on error: it points just after the last message handled
if err != nil {
	log.Print(err)
}
```

If the callback returns an error, `ListAll` stops and returns it together with the cursor of the last message the callback accepted, so the next poll resumes without skipping or repeating anything.

## Types

Response fields that the server may send as `null` are plain Go strings where an empty string means absent (for example `Email.Ownsend.Reason`, `InboundSummary.Subject`, `InboundList.NextBefore`). Fields where empty and absent differ are pointers (`Email.HTML`, `Email.Text`, `Email.ScheduledAt`, `InboundMessage.FromAddr`, `InboundMessage.Rule`). In requests, an empty field is left out: `HTML: ""` means no HTML part, and `ReplyTo` is a single address, so a template's reply-to cannot be cleared from the Go SDK yet (leave it empty to use the template's).

## Errors

Every method returns an `*ownsend.Error` for an API error or a network failure:

```go
_, err := client.Emails.Send(ctx, req, nil)
var apiErr *ownsend.Error
if errors.As(err, &apiErr) {
	fmt.Println(apiErr.StatusCode, apiErr.Name, apiErr.Message)
	fmt.Println(apiErr.RequestID)  // X-Ownsend-Request-Id: quote it when reporting a problem
	fmt.Println(apiErr.RetryAfter) // from Retry-After, 0 when absent
	switch apiErr.Name {
	case ownsend.NameValidationError, ownsend.NameForbiddenSender:
		// fix the request
	case ownsend.NameRateLimitExceeded, ownsend.NameProviderQuotaExceeded:
		// wait apiErr.RetryAfter, then retry with the same idempotency key
	}
}
```

Match on `Name`, not on the message. The server's names are exported as constants (`NameMissingAPIKey`, `NameInvalidAPIKey`, `NameInvalidParameter`, `NameInvalidIdempotencyKey`, `NameAppPaused`, `NameForbiddenSender`, `NameRecipientNotAllowed`, `NameNotFound`, `NameInvalidIdempotentRequest`, `NameConcurrentIdempotentRequests`, `NameIdempotentRequestRejected`, `NameValidationError`, `NameAllRecipientsSuppressed`, `NameDailyQuotaExceeded`, `NameRateLimitExceeded`, `NameProviderQuotaExceeded`, `NameProviderError`, `NameSendingDisabled`, `NameStorageFull`, `NameInternalError`). Two more come from the SDK:

- `NameApplicationError`: the answer was not Ownsend's error envelope (a proxy's HTML page, for example); `Message` holds the HTTP status and the start of the body.
- `NameNetworkError`: no answer at all (DNS, connection refused, timeout, canceled context). `StatusCode` is 0 and `errors.Is(err, context.DeadlineExceeded)` works.

## Idempotency and retries

The SDK never retries on its own: a send repeated without an idempotency key can go out twice.

To retry safely, give each logical email a stable `IdempotencyKey` (1 to 256 characters, such as `order-4821-receipt`) and retry yourself on network errors, 429 and 5xx. `(*Error).Retryable()` reports whether a retry may help. For 24 hours, a repeat with the same key and the same body sends nothing again and answers with `Replayed` set. The answer is the stored one, except when the first answer was a 202: then the replay reports the email's current state, so it may come back as 200, as 202 again, or as an error (for example `provider_error` if Cloudflare refused it in the meantime).

```go
opts := &ownsend.SendOptions{IdempotencyKey: "order-4821-receipt"}
for attempt := 0; attempt < 4; attempt++ {
	res, err := client.Emails.Send(ctx, req, opts)
	var apiErr *ownsend.Error
	if err == nil || !errors.As(err, &apiErr) || !apiErr.Retryable() {
		return res, err
	}
	wait := apiErr.RetryAfter
	if wait == 0 {
		wait = time.Duration(1<<attempt) * time.Second
	}
	time.Sleep(wait)
}
```

The same key with a different body is `invalid_idempotent_request`; a repeat while the first request is still running is `concurrent_idempotent_requests` (retry shortly); a key whose first request was not admitted is `idempotent_request_rejected` (use a new key). In a batch, the key covers each email by its position.

Do not resend a 202 (`Status == "unknown"`) without the same idempotency key: it may already have gone out.

## Webhooks

Ownsend signs each webhook with the `Ownsend-Signature` header. (It has this name since Ownsend 0.1.36; before, it was `Courier-Signature`.) Verify it against the raw request body, before parsing, with the `webhook` package:

```go
import "github.com/ownsend-dev/ownsend-go/webhook"

http.HandleFunc("/webhooks/ownsend", func(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}
	ev, err := webhook.Verify(body, r.Header.Get(webhook.SignatureHeader), os.Getenv("OWNSEND_WEBHOOK_SECRET"))
	if err != nil {
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}
	switch {
	case ev.IsEmail():
		d, _ := ev.EmailData()
		log.Printf("%s: %s is %s", ev.Type, d.Recipient.Address, d.Recipient.Status)
	case ev.Type == webhook.EventInboundReceived:
		d, _ := ev.InboundData()
		log.Printf("inbound %s from %s", d.Inbound.ID, d.Inbound.From)
	}
	w.WriteHeader(http.StatusNoContent) // any 2xx within 10 seconds
})
```

The secret is the whole `whsec_…` string the dashboard showed. While a rotated secret is still valid (24 hours), deliveries carry one signature per secret, so either secret verifies. To switch your receiver without a gap, give a `Verifier` both:

```go
v := webhook.Verifier{
	Secrets:   []string{newSecret, oldSecret},
	Tolerance: 5 * time.Minute, // the default
}
ev, err := v.Verify(body, r.Header.Get(webhook.SignatureHeader))
```

A request is accepted when any signature matches any secret (compared in constant time) and its timestamp is within the tolerance of now. Errors wrap `webhook.ErrMissingSignature`, `ErrMalformedHeader`, `ErrTimestamp`, `ErrNoMatch` or `ErrNoSecret`.

`ev.Data` is the raw `data` object. `EmailData()`, `InboundData()` and `AlertData()` decode it for email events (`email.sent`, `email.delivered`, `email.delivery_delayed`, `email.bounced`, `email.complained`, `email.failed`, `email.suppressed`, `email.unknown`), `inbound.received`, and the owner's alert webhook (`alert.opened`, `alert.resolved`, `alert.test`). For email and inbound events, deduplicate on `ev.ID`: it is stable across retries and replays. Alert webhooks have no `id`; deduplicate them on `ev.Type` plus the alert's `id` from `AlertData()` (alert.test carries neither, so do not dedupe it). Inbound attachment URLs in a webhook are signed links that expire 15 minutes after the delivery attempt; download them when the event arrives, or later with `client.Inbound.Attachment`.

`webhook.Sign(body, time.Now(), secret)` builds a valid header, for testing your handler.

## Tests

```sh
go test -race ./...
```

The end-to-end tests run against a real install, with a sandbox key, only when asked:

```sh
OWNSEND_E2E_BASE_URL=https://ownsend.example.com OWNSEND_E2E_KEY=os_test_… \
OWNSEND_E2E_FROM=e2e@mail.example.com OWNSEND_E2E_TO=someone@example.org \
go test -tags e2e -run E2E -v .
```

## License

MIT
