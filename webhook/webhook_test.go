package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// serverSignPayload reimplements src/webhooks.ts signPayload line for line,
// independently of this package's Sign:
//
//	hmacHex(secret, data): HMAC-SHA256 keyed with TextEncoder.encode(secret)
//	(the secret's UTF-8 bytes, "whsec_" prefix included) over
//	TextEncoder.encode(data), lowercase hex.
//	signPayload(secrets, body, t): "t=<t>" then ",v1=<hmacHex(s, `${t}.${body}`)>" per secret.
func serverSignPayload(secrets []string, body string, t int64) string {
	parts := []string{fmt.Sprintf("t=%d", t)}
	for _, s := range secrets {
		m := hmac.New(sha256.New, []byte(s))
		m.Write([]byte(fmt.Sprintf("%d.%s", t, body)))
		parts = append(parts, "v1="+hex.EncodeToString(m.Sum(nil)))
	}
	return strings.Join(parts, ",")
}

// fixedBody, fixedSecret, fixedT and fixedHeader were produced by running the
// server's hmacHex/signPayload (WebCrypto, as in src/webhooks.ts) under Node.
// The body has non-ASCII characters so UTF-8 handling is pinned too.
const (
	fixedBody   = `{"type":"email.delivered","id":"evt_em_01M976F6YNPKKBE4TGS9VW0RTG_rc_01M976F6ZQ2X3B_delivered","created_at":"2026-12-06T10:21:09.108Z","api_version":"2026-12-01","data":{"email":{"id":"em_01M976F6YNPKKBE4TGS9VW0RTG","from":"Shop <noreply@mail.example.com>","to":["ann@example.org"],"subject":"Your receipt — café","created_at":"2026-12-06T10:21:04.512Z","message_id":"<abc@mail.example.com>"},"recipient":{"address":"ann@example.org","status":"delivered","terminal":true,"reason":null,"at":"2026-12-06T10:21:09.108Z"}}}`
	fixedSecret = "whsec_test_secret_0123456789abcdef"
	fixedT      = 1765016469
	fixedHeader = "t=1765016469,v1=bc020f92a18c1292efbd34e3891c0055b21994dc9547f6af4d5de13eccfacb40"
	// Two secrets (new, old) as during a rotation.
	fixedHeaderTwo = "t=1765016469,v1=be2338daa323d2a67c3fd916e73a74f4c84b3bd5a23fe9a5718aaf05f0ca7fb6,v1=34ae2b2d4584266bfeba00004517d98d2e61637be1d9105fb2477a9f0cb4c948"
)

func at(unix int64) func() time.Time { return func() time.Time { return time.Unix(unix, 0) } }

func TestFixedVectorFromNode(t *testing.T) {
	if got := serverSignPayload([]string{fixedSecret}, fixedBody, fixedT); got != fixedHeader {
		t.Fatalf("test reimplementation disagrees with the server:\n%s\n%s", got, fixedHeader)
	}
	if got := serverSignPayload([]string{"whsec_new_secret", "whsec_old_secret"}, fixedBody, fixedT); got != fixedHeaderTwo {
		t.Fatalf("two-secret reimplementation disagrees with the server:\n%s\n%s", got, fixedHeaderTwo)
	}
	if got := Sign([]byte(fixedBody), time.Unix(fixedT, 0), fixedSecret); got != fixedHeader {
		t.Errorf("Sign = %s", got)
	}
	ev, err := Verifier{Secrets: []string{fixedSecret}, Now: at(fixedT + 10)}.Verify([]byte(fixedBody), fixedHeader)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Type != EventEmailDelivered || ev.APIVersion != "2026-12-01" {
		t.Errorf("event %+v", ev)
	}
	d, err := ev.EmailData()
	if err != nil {
		t.Fatal(err)
	}
	if d.Email.Subject != "Your receipt — café" || d.Recipient.Status != "delivered" || !d.Recipient.Terminal || d.Email.MessageID != "<abc@mail.example.com>" {
		t.Errorf("data %+v", d)
	}
	// The old secret alone still verifies the rotation header.
	if _, err := (Verifier{Secrets: []string{"whsec_old_secret"}, Now: at(fixedT)}).Verify([]byte(fixedBody), fixedHeaderTwo); err != nil {
		t.Errorf("old secret: %v", err)
	}
}

func TestVerifyTable(t *testing.T) {
	const secret = "whsec_c2VjcmV0LXNpZ25pbmcta2V5LWZvci10ZXN0cw"
	body := `{"type":"email.sent","id":"evt_1","created_at":"2026-12-13T10:00:00.000Z","api_version":"2026-12-01","data":{"email":{"id":"em_1"},"recipient":{"address":"a@b.c","status":"sent","terminal":false,"reason":null,"at":"2026-12-13T10:00:00.000Z"}}}`
	now := int64(1_800_000_000)
	valid := serverSignPayload([]string{secret}, body, now)
	wrongSig := serverSignPayload([]string{"whsec_other"}, body, now)
	wrongV1 := strings.TrimPrefix(wrongSig, fmt.Sprintf("t=%d,", now))
	goodV1 := strings.TrimPrefix(valid, fmt.Sprintf("t=%d,", now))

	cases := []struct {
		name    string
		body    string
		header  string
		secrets []string
		tol     time.Duration
		want    error // nil: accepted
	}{
		{"valid", body, valid, []string{secret}, 0, nil},
		{"valid uppercase hex", body, fmt.Sprintf("t=%d,v1=%s", now, strings.ToUpper(strings.TrimPrefix(goodV1, "v1="))), []string{secret}, 0, nil},
		{"valid with spaces", body, fmt.Sprintf(" t=%d , %s ", now, goodV1), []string{secret}, 0, nil},
		{"two v1, only the second valid", body, fmt.Sprintf("t=%d,%s,%s", now, wrongV1, goodV1), []string{secret}, 0, nil},
		{"two v1, only the first valid", body, fmt.Sprintf("t=%d,%s,%s", now, goodV1, wrongV1), []string{secret}, 0, nil},
		{"rotation: second secret matches", body, valid, []string{"whsec_new", secret}, 0, nil},
		{"unknown key ignored", body, valid + ",v0=abc", []string{secret}, 0, nil},
		{"at the tolerance edge", body, serverSignPayload([]string{secret}, body, now-300), []string{secret}, 0, nil},
		{"expired", body, serverSignPayload([]string{secret}, body, now-301), []string{secret}, 0, ErrTimestamp},
		{"future beyond tolerance", body, serverSignPayload([]string{secret}, body, now+301), []string{secret}, 0, ErrTimestamp},
		{"custom tolerance", body, serverSignPayload([]string{secret}, body, now-3600), []string{secret}, 2 * time.Hour, nil},
		{"custom tolerance exceeded", body, serverSignPayload([]string{secret}, body, now-61), []string{secret}, time.Minute, ErrTimestamp},
		{"tampered body", strings.Replace(body, "a@b.c", "x@b.c", 1), valid, []string{secret}, 0, ErrNoMatch},
		{"body with trailing newline", body + "\n", valid, []string{secret}, 0, ErrNoMatch},
		{"wrong secret", body, valid, []string{"whsec_wrong"}, 0, ErrNoMatch},
		{"secret without whsec_ prefix", body, valid, []string{strings.TrimPrefix(secret, "whsec_")}, 0, ErrNoMatch},
		{"timestamp swapped", body, fmt.Sprintf("t=%d,%s", now+1, goodV1), []string{secret}, 0, ErrNoMatch},
		{"missing t", body, goodV1, []string{secret}, 0, ErrMalformedHeader},
		{"t not a number", body, "t=abc," + goodV1, []string{secret}, 0, ErrMalformedHeader},
		{"t twice", body, fmt.Sprintf("t=%d,t=%d,%s", now, now, goodV1), []string{secret}, 0, ErrMalformedHeader},
		{"no v1", body, fmt.Sprintf("t=%d", now), []string{secret}, 0, ErrMalformedHeader},
		{"part without =", body, fmt.Sprintf("t=%d,%s,garbage", now, goodV1), []string{secret}, 0, ErrMalformedHeader},
		{"malformed header", body, "not a signature", []string{secret}, 0, ErrMalformedHeader},
		{"empty header", body, "", []string{secret}, 0, ErrMissingSignature},
		{"no secret", body, valid, nil, 0, ErrNoSecret},
		{"empty secret", body, valid, []string{""}, 0, ErrNoSecret},
		{"t far in the future", body, serverSignPayload([]string{secret}, body, now+10_000_000_000), []string{secret}, 0, ErrTimestamp},
		{"t far in the past", body, serverSignPayload([]string{secret}, body, 1), []string{secret}, 0, ErrTimestamp},
		{"t near max int64", body, "t=9223372036854775807," + goodV1, []string{secret}, 0, ErrTimestamp},
		{"truncated v1", body, fmt.Sprintf("t=%d,%s", now, goodV1[:len(goodV1)-2]), []string{secret}, 0, ErrNoMatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev, err := Verifier{Secrets: tc.secrets, Tolerance: tc.tol, Now: at(now)}.Verify([]byte(tc.body), tc.header)
			if tc.want == nil {
				if err != nil || ev == nil || ev.Type != EventEmailSent {
					t.Errorf("want accepted, got %v", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
			if ev != nil {
				t.Error("event returned with an error")
			}
		})
	}
}

func TestVerifyDefaultsToNow(t *testing.T) {
	body := `{"type":"alert.test","created_at":"2026-12-13T10:00:00.000Z","text":"Ownsend: test alert.","content":"Ownsend: test alert.","data":{"courier":"ownsend.example.com"}}`
	h := serverSignPayload([]string{"whsec_a"}, body, time.Now().Unix())
	ev, err := Verify([]byte(body), h, "whsec_a")
	if err != nil {
		t.Fatal(err)
	}
	if ev.Type != EventAlertTest || ev.Text == "" || ev.ID != "" {
		t.Errorf("got %+v", ev)
	}
	a, err := ev.AlertData()
	if err != nil || a.Courier != "ownsend.example.com" {
		t.Errorf("alert data %+v %v", a, err)
	}
	old := serverSignPayload([]string{"whsec_a"}, body, time.Now().Add(-10*time.Minute).Unix())
	if _, err := Verify([]byte(body), old, "whsec_a"); !errors.Is(err, ErrTimestamp) {
		t.Errorf("old: %v", err)
	}
}

func TestVerifiedButNotJSON(t *testing.T) {
	h := serverSignPayload([]string{"whsec_a"}, "not json", 100)
	_, err := Verifier{Secrets: []string{"whsec_a"}, Now: at(100)}.Verify([]byte("not json"), h)
	if err == nil || errors.Is(err, ErrNoMatch) {
		t.Errorf("got %v", err)
	}
}

func TestInboundData(t *testing.T) {
	body := `{"type":"inbound.received","id":"evt_in_01","created_at":"2026-12-06T11:02:13.004Z","api_version":"2026-12-01","data":{"inbound":{
		"id":"in_01","domain":"mail.example.com","received_at":"2026-12-06T11:02:13.004Z",
		"envelope":{"from":"bob@example.org","to":"support@mail.example.com"},"from":"Bob <bob@example.org>",
		"to":["support@mail.example.com"],"cc":[],"from_addr":{"name":"Bob","address":"bob@example.org"},"reply_to":[],
		"to_addrs":[{"name":null,"address":"support@mail.example.com"}],"cc_addrs":[],"subject":"Re: invoice March",
		"message_id":"<abc@example.org>","date":"Sat, 6 Dec 2026 12:02:10 +0100","size_bytes":48213,
		"auth":{"spf":"pass","dkim":"pass","dmarc":"pass"},"rule":{"id":"rl_1","name":"support"},
		"text":"Hi","html":"<p>Hi</p>","truncated":true,"parsed":true,"note":null,
		"headers":[{"name":"Message-ID","value":"<abc@example.org>"}],"headers_truncated":false,
		"attachments":[{"n":0,"filename":"invoice.pdf","content_type":"application/pdf","size":41200,"content_id":null,"related":false,"url":null}]}}}`
	h := serverSignPayload([]string{"whsec_in"}, body, 500)
	ev, err := Verifier{Secrets: []string{"whsec_in"}, Now: at(500)}.Verify([]byte(body), h)
	if err != nil {
		t.Fatal(err)
	}
	d, err := ev.InboundData()
	if err != nil {
		t.Fatal(err)
	}
	in := d.Inbound
	if in.ID != "in_01" || !in.Truncated || in.Attachments[0].URL != "" || in.Rule.ID != "rl_1" || in.FromAddr.Name != "Bob" {
		t.Errorf("got %+v", in)
	}
	if _, err := ev.EmailData(); err == nil {
		t.Error("EmailData on an inbound event")
	}
	if _, err := ev.AlertData(); err == nil {
		t.Error("AlertData on an inbound event")
	}
}

func TestEmailDataTruncated(t *testing.T) {
	ev := &Event{Type: EventEmailBounced, Data: []byte(`{"truncated":true}`)}
	d, err := ev.EmailData()
	if err != nil || !d.Truncated {
		t.Errorf("got %+v %v", d, err)
	}
	if _, err := ev.InboundData(); err == nil {
		t.Error("InboundData on an email event")
	}
}
