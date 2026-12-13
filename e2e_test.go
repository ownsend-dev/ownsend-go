//go:build e2e

// End-to-end tests against a real Ownsend install. Run them with a sandbox
// key (os_test_...), which checks everything but never hands mail to
// Cloudflare:
//
//	OWNSEND_E2E_BASE_URL=https://ownsend.example.com \
//	OWNSEND_E2E_KEY=os_test_... \
//	OWNSEND_E2E_FROM=e2e@mail.example.com \
//	OWNSEND_E2E_TO=someone@example.org \
//	go test -tags e2e -run E2E -v ./...
package ownsend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

type e2eEnv struct {
	c        *Client
	from, to string
}

func e2eSetup(t *testing.T) e2eEnv {
	t.Helper()
	base, key := os.Getenv("OWNSEND_E2E_BASE_URL"), os.Getenv("OWNSEND_E2E_KEY")
	from, to := os.Getenv("OWNSEND_E2E_FROM"), os.Getenv("OWNSEND_E2E_TO")
	if base == "" || key == "" || from == "" || to == "" {
		t.Skip("set OWNSEND_E2E_BASE_URL, OWNSEND_E2E_KEY, OWNSEND_E2E_FROM and OWNSEND_E2E_TO to run the e2e tests")
	}
	if !strings.HasPrefix(key, "os_test_") && !strings.HasPrefix(key, "cr_test_") {
		t.Log("warning: OWNSEND_E2E_KEY is not a sandbox key; these tests send real mail")
	}
	c, err := NewClient(key, base, WithUserAgent("ownsend-go-e2e"))
	if err != nil {
		t.Fatal(err)
	}
	return e2eEnv{c: c, from: from, to: to}
}

func (e e2eEnv) email(subject string) SendEmailRequest {
	return SendEmailRequest{From: e.from, To: []string{e.to}, Subject: subject, Text: "Sent by the ownsend-go e2e tests.", Tags: []Tag{{Name: "suite", Value: "ownsend-go-e2e"}}}
}

func nonce() string { return fmt.Sprintf("%d", time.Now().UnixNano()) }

func TestE2ESendAndGet(t *testing.T) {
	e := e2eSetup(t)
	ctx := context.Background()
	req := e.email("ownsend-go e2e send " + nonce())
	res, err := e.c.Emails.Send(ctx, &req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.ID == "" {
		t.Fatalf("no id: %+v", res)
	}
	got, err := e.c.Emails.Get(ctx, res.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != res.ID || got.Subject != req.Subject || len(got.To) != 1 {
		t.Errorf("got %+v", got)
	}
	_, err = e.c.Emails.Get(ctx, "em_00000000000000000000000000")
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Name != NameNotFound || apiErr.RequestID == "" {
		t.Errorf("unknown id: %v", err)
	}
}

func TestE2EScheduleUpdateCancel(t *testing.T) {
	e := e2eSetup(t)
	ctx := context.Background()
	req := e.email("ownsend-go e2e scheduled " + nonce())
	req.ScheduledAt = "in 1 hour"
	res, err := e.c.Emails.Send(ctx, &req, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.c.Emails.Get(ctx, res.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastEvent != "scheduled" || got.ScheduledAt == nil {
		t.Errorf("after send: %+v", got)
	}
	if _, err := e.c.Emails.Update(ctx, res.ID, "in 2 hours"); err != nil {
		t.Fatal(err)
	}
	ref, err := e.c.Emails.Cancel(ctx, res.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ref.ID != res.ID {
		t.Errorf("cancel: %+v", ref)
	}
	got, err = e.c.Emails.Get(ctx, res.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastEvent != "canceled" {
		t.Errorf("after cancel: last_event %q", got.LastEvent)
	}
	_, err = e.c.Emails.Update(ctx, res.ID, "in 3 hours")
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Name != NameValidationError {
		t.Errorf("rescheduling a canceled email: %v", err)
	}
}

func TestE2EBatchStrict(t *testing.T) {
	e := e2eSetup(t)
	ctx := context.Background()
	n := nonce()
	res, err := e.c.Batch.Send(ctx, []SendEmailRequest{e.email("ownsend-go e2e batch 1 " + n), e.email("ownsend-go e2e batch 2 " + n)}, &BatchOptions{Validation: BatchStrict})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Data) != 2 {
		t.Errorf("got %+v", res)
	}
	bad := e.email("")
	_, err = e.c.Batch.Send(ctx, []SendEmailRequest{e.email("ownsend-go e2e batch ok " + n), bad}, &BatchOptions{Validation: BatchStrict})
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Name != NameValidationError || !strings.HasPrefix(apiErr.Message, "emails[1]") {
		t.Errorf("strict refusal: %v", err)
	}
}

func TestE2EBatchPermissive(t *testing.T) {
	e := e2eSetup(t)
	n := nonce()
	bad := e.email("")
	res, err := e.c.Batch.Send(context.Background(), []SendEmailRequest{e.email("ownsend-go e2e permissive " + n), bad}, &BatchOptions{Validation: BatchPermissive})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Data) != 1 || len(res.Errors) != 1 || res.Errors[0].Index != 1 {
		t.Errorf("got %+v", res)
	}
}

func TestE2EIdempotencyReplay(t *testing.T) {
	e := e2eSetup(t)
	ctx := context.Background()
	key := "ownsend-go-e2e-" + nonce()
	req := e.email("ownsend-go e2e idempotency " + key)
	first, err := e.c.Emails.Send(ctx, &req, &SendOptions{IdempotencyKey: key})
	if err != nil {
		t.Fatal(err)
	}
	if first.Replayed {
		t.Error("first send marked replayed")
	}
	second, err := e.c.Emails.Send(ctx, &req, &SendOptions{IdempotencyKey: key})
	if err != nil {
		t.Fatal(err)
	}
	if !second.Replayed || second.ID != first.ID {
		t.Errorf("replay: %+v vs %+v", second, first)
	}
	changed := req
	changed.Text = "different body"
	_, err = e.c.Emails.Send(ctx, &changed, &SendOptions{IdempotencyKey: key})
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Name != NameInvalidIdempotentRequest {
		t.Errorf("changed body: %v", err)
	}
}

func TestE2EInboundList(t *testing.T) {
	e := e2eSetup(t)
	ctx := context.Background()
	l, err := e.c.Inbound.List(ctx, &ListInboundParams{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if l.Object != "list" {
		t.Errorf("got %+v", l)
	}
	count := 0
	next, err := e.c.Inbound.ListAll(ctx, "", 50, func(InboundSummary) error { count++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(next, "ic_") {
		t.Errorf("next_after %q", next)
	}
	t.Logf("%d inbound messages stored, cursor %s", count, next)
}
