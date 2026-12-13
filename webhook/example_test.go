package webhook_test

import (
	"io"
	"log"
	"net/http"
	"os"

	"github.com/ownsend-dev/ownsend-go/webhook"
)

func Example() {
	secret := os.Getenv("OWNSEND_WEBHOOK_SECRET") // whsec_...
	http.HandleFunc("/webhooks/ownsend", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "read error", http.StatusBadRequest)
			return
		}
		ev, err := webhook.Verify(body, r.Header.Get(webhook.SignatureHeader), secret)
		if err != nil {
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		switch {
		case ev.IsEmail():
			d, err := ev.EmailData()
			if err != nil {
				http.Error(w, "bad payload", http.StatusBadRequest)
				return
			}
			log.Printf("%s: %s is %s", ev.Type, d.Recipient.Address, d.Recipient.Status)
		case ev.Type == webhook.EventInboundReceived:
			d, err := ev.InboundData()
			if err != nil {
				http.Error(w, "bad payload", http.StatusBadRequest)
				return
			}
			log.Printf("inbound %s from %s", d.Inbound.ID, d.Inbound.From)
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
