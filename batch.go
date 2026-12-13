package ownsend

import (
	"context"
	"net/http"
)

// BatchValidationHeader is the header that selects the batch validation mode.
const BatchValidationHeader = "x-batch-validation"

// BatchValidation is the batch validation mode.
type BatchValidation string

const (
	// BatchStrict (the server's default): one refused email refuses the whole
	// batch and nothing is sent.
	BatchStrict BatchValidation = "strict"
	// BatchPermissive: the emails that pass are sent; the others are listed
	// in BatchResponse.Errors.
	BatchPermissive BatchValidation = "permissive"
)

// BatchService is the /emails/batch resource.
type BatchService struct{ c *Client }

// BatchOptions are per-request options for Batch.Send.
type BatchOptions struct {
	// IdempotencyKey covers each email by its position for 24 hours: a
	// retried batch returns the same ids and sends nothing again.
	IdempotencyKey string
	// Validation is sent as x-batch-validation when set.
	Validation BatchValidation
}

// BatchResponse lists the ids in request order. In permissive mode, refused
// emails are left out of Data and listed in Errors by their index.
type BatchResponse struct {
	Data   []BatchEmail `json:"data"`
	Errors []BatchError `json:"errors,omitempty"`
}

// BatchEmail is one admitted email of a batch.
type BatchEmail struct {
	ID string `json:"id"`
}

// BatchError is one refused email of a permissive batch. Message starts with
// the error name, as in "validation_error: subject is required.".
type BatchError struct {
	Index   int    `json:"index"`
	Message string `json:"message"`
}

// Send sends 1 to 100 emails (POST /emails/batch). Attachments are not
// accepted in a batch. The SDK does not enforce the limits; the server does.
func (s *BatchService) Send(ctx context.Context, emails []SendEmailRequest, opts *BatchOptions) (*BatchResponse, error) {
	if emails == nil {
		emails = []SendEmailRequest{}
	}
	r := request{method: http.MethodPost, path: "/emails/batch", body: emails, headers: map[string]string{}}
	if opts != nil {
		if opts.IdempotencyKey != "" {
			r.headers[IdempotencyKeyHeader] = opts.IdempotencyKey
		}
		if opts.Validation != "" {
			r.headers[BatchValidationHeader] = string(opts.Validation)
		}
	}
	out := &BatchResponse{}
	if _, err := s.c.doJSON(ctx, r, out); err != nil {
		return nil, err
	}
	return out, nil
}
