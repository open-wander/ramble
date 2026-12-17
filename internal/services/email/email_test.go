package email

import (
	"bytes"
	"errors"
	"io"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func TestValidateEmail_ErrorOmitsAddress(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{"header injection", "bad\r\nBcc: x@y.z", true},
		{"no at sign", "no-at-sign.example", true},
		{"double at", "a@b@c", true},
		{"valid", "user@example.com", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := validateEmail(tt.input)
			if !tt.wantErr {
				if err != nil || got != tt.input {
					t.Fatalf("validateEmail = %q, %v", got, err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected error")
			}
			if strings.Contains(err.Error(), tt.input) {
				t.Errorf("error %q contains the input address", err)
			}
			if errors.Unwrap(err) == nil {
				t.Errorf("error %q no longer wraps the parse error", err)
			}
		})
	}
}

func TestSendResetEmail_MissingConfig(t *testing.T) {
	// Clear all SMTP config
	t.Setenv("SMTP_HOST", "")
	t.Setenv("SMTP_USER", "")
	t.Setenv("SMTP_PASSWORD", "")

	err := SendResetEmail("test@example.com", "https://example.com/reset?token=abc")
	if err == nil {
		t.Error("SendResetEmail() should error with missing config")
	}
	if err.Error() != "SMTP configuration missing" {
		t.Errorf("Error = %v, want 'SMTP configuration missing'", err)
	}
}

func TestSendResetEmail_MissingHost(t *testing.T) {
	t.Setenv("SMTP_HOST", "")
	t.Setenv("SMTP_USER", "user")
	t.Setenv("SMTP_PASSWORD", "password")

	err := SendResetEmail("test@example.com", "https://example.com/reset")
	if err == nil {
		t.Error("SendResetEmail() should error with missing host")
	}
}

func TestSendResetEmail_MissingUser(t *testing.T) {
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_USER", "")
	t.Setenv("SMTP_PASSWORD", "password")

	err := SendResetEmail("test@example.com", "https://example.com/reset")
	if err == nil {
		t.Error("SendResetEmail() should error with missing user")
	}
}

func TestSendResetEmail_MissingPassword(t *testing.T) {
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_USER", "user")
	t.Setenv("SMTP_PASSWORD", "")

	err := SendResetEmail("test@example.com", "https://example.com/reset")
	if err == nil {
		t.Error("SendResetEmail() should error with missing password")
	}
}

func TestSendVerificationEmail_MissingConfig(t *testing.T) {
	// Clear all SMTP config
	t.Setenv("SMTP_HOST", "")
	t.Setenv("SMTP_USER", "")
	t.Setenv("SMTP_PASSWORD", "")

	err := SendVerificationEmail("test@example.com", "https://example.com/verify?token=abc")
	if err == nil {
		t.Error("SendVerificationEmail() should error with missing config")
	}
	if err.Error() != "SMTP configuration missing" {
		t.Errorf("Error = %v, want 'SMTP configuration missing'", err)
	}
}

func TestSendVerificationEmail_MissingHost(t *testing.T) {
	t.Setenv("SMTP_HOST", "")
	t.Setenv("SMTP_USER", "user")
	t.Setenv("SMTP_PASSWORD", "password")

	err := SendVerificationEmail("test@example.com", "https://example.com/verify")
	if err == nil {
		t.Error("SendVerificationEmail() should error with missing host")
	}
}

func TestSendVerificationEmail_MissingUser(t *testing.T) {
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_USER", "")
	t.Setenv("SMTP_PASSWORD", "password")

	err := SendVerificationEmail("test@example.com", "https://example.com/verify")
	if err == nil {
		t.Error("SendVerificationEmail() should error with missing user")
	}
}

func TestSendVerificationEmail_MissingPassword(t *testing.T) {
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_USER", "user")
	t.Setenv("SMTP_PASSWORD", "")

	err := SendVerificationEmail("test@example.com", "https://example.com/verify")
	if err == nil {
		t.Error("SendVerificationEmail() should error with missing password")
	}
}

func TestSendEmailWithTLS_ConnectionError(t *testing.T) {
	// Try to connect to a non-existent server
	t.Setenv("SMTP_HOST", "localhost")
	t.Setenv("SMTP_PORT", "99999") // Invalid port
	t.Setenv("SMTP_USER", "user")
	t.Setenv("SMTP_PASSWORD", "password")
	t.Setenv("FROM_ADDRESS", "noreply@example.com")

	err := SendResetEmail("test@example.com", "https://example.com/reset")
	if err == nil {
		t.Error("sendEmailWithTLS() should error on connection failure")
	}
}

func TestComposeMessage_Headers(t *testing.T) {
	now := time.Date(2026, 12, 17, 16, 39, 24, 0, time.UTC)
	msg, err := composeMessage("no-reply@openwander.example", "test@example.com", "RMBL Password Reset", "link\r\n", now)
	if err != nil {
		t.Fatalf("composeMessage: %v", err)
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(msg))
	if err != nil {
		t.Fatalf("message does not parse: %v", err)
	}
	h := parsed.Header
	tests := []struct {
		header string
		want   string
	}{
		{"From", "no-reply@openwander.example"},
		{"To", "test@example.com"},
		{"Subject", "RMBL Password Reset"},
		{"Date", "Thu, 17 Dec 2026 16:39:24 +0000"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=UTF-8"},
	}
	for _, tt := range tests {
		if got := h[textproto.CanonicalMIMEHeaderKey(tt.header)]; len(got) != 1 || got[0] != tt.want {
			t.Errorf("%s = %q, want exactly [%q]", tt.header, got, tt.want)
		}
	}
	if _, err := h.Date(); err != nil {
		t.Errorf("Date does not parse: %v", err)
	}
	id := h.Get("Message-ID")
	if !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, "@openwander.example>") {
		t.Errorf("Message-ID = %q, want <...@openwander.example>", id)
	}
	body, _ := io.ReadAll(parsed.Body)
	if string(body) != "link\r\n" {
		t.Errorf("body = %q", body)
	}
}

func TestComposeMessage_UniqueMessageID(t *testing.T) {
	a, _ := composeMessage("a@example.org", "b@example.org", "s", "x", time.Now())
	b, _ := composeMessage("a@example.org", "b@example.org", "s", "x", time.Now())
	ma, _ := mail.ReadMessage(bytes.NewReader(a))
	mb, _ := mail.ReadMessage(bytes.NewReader(b))
	if ma.Header.Get("Message-ID") == mb.Header.Get("Message-ID") {
		t.Error("two messages got the same Message-ID")
	}
}

func TestComposeMessage_RejectsHeaderInjection(t *testing.T) {
	tests := []struct {
		name, from, to string
	}{
		{"recipient with CRLF", "a@example.org", "b@example.org\r\nBcc: c@example.org"},
		{"sender with CRLF", "a@example.org\r\nBcc: c@example.org", "b@example.org"},
		{"empty recipient", "a@example.org", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := composeMessage(tt.from, tt.to, "s", "x", time.Now()); err == nil {
				t.Error("composeMessage accepted an unsafe address")
			}
		})
	}
}

// Helper function
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsHelper(s, substr))
}

func containsHelper(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
