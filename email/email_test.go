package email

import (
	"errors"
	"testing"
)

type recordingSender struct {
	got Message
	err error
}

func (r *recordingSender) Send(msg Message) error {
	r.got = msg
	return r.err
}

// These tests swap package globals (Default, globalEmailTo), so they can't
// run in parallel.
func TestSend(t *testing.T) {
	sendErr := errors.New("smtp down")

	tests := []struct {
		name         string
		configured   bool
		globalTo     string
		senderErr    error
		msg          Message
		wantErr      error
		wantDelivery bool
		wantTo       string
	}{
		{
			name:    "no sender configured",
			msg:     Message{To: "a@example.com"},
			wantErr: ErrNotConfigured,
		},
		{
			name:         "delivers to the requested recipient",
			configured:   true,
			msg:          Message{To: "a@example.com", Subject: "hi", Text: "body"},
			wantDelivery: true,
			wantTo:       "a@example.com",
		},
		{
			name:         "GLOBAL_EMAIL_TO overrides the recipient",
			configured:   true,
			globalTo:     "catchall@example.com",
			msg:          Message{To: "a@example.com"},
			wantDelivery: true,
			wantTo:       "catchall@example.com",
		},
		{
			name:         "sender error is returned unchanged",
			configured:   true,
			senderErr:    sendErr,
			msg:          Message{To: "a@example.com"},
			wantErr:      sendErr,
			wantDelivery: true,
			wantTo:       "a@example.com",
		},
		{
			name:     "GLOBAL_EMAIL_TO without a sender still reports not configured",
			globalTo: "catchall@example.com",
			msg:      Message{To: "a@example.com"},
			wantErr:  ErrNotConfigured,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origDefault, origTo := Default, globalEmailTo
			t.Cleanup(func() { Default, globalEmailTo = origDefault, origTo })

			rec := &recordingSender{err: tt.senderErr}
			Default = nil
			if tt.configured {
				Default = rec
			}
			globalEmailTo = tt.globalTo

			err := Send(tt.msg)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
			if !tt.wantDelivery {
				if rec.got != (Message{}) {
					t.Errorf("sender received %+v, want no delivery", rec.got)
				}
				return
			}
			if rec.got.To != tt.wantTo {
				t.Errorf("To = %q, want %q", rec.got.To, tt.wantTo)
			}
			if rec.got.Subject != tt.msg.Subject || rec.got.Text != tt.msg.Text || rec.got.HTML != tt.msg.HTML {
				t.Errorf("message body changed: got %+v, want %+v (To aside)", rec.got, tt.msg)
			}
		})
	}
}
