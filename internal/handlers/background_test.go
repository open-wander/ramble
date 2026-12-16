package handlers

import (
	"errors"
	"fmt"
	"testing"
)

func TestIsPermanentError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{
			name:     "nil error",
			err:      nil,
			expected: false,
		},
		{
			name:     "404 status code",
			err:      errors.New("HTTP 404 not found"),
			expected: true,
		},
		{
			name:     "not found message",
			err:      errors.New("file Not Found on server"),
			expected: true,
		},
		{
			name:     "403 status code",
			err:      errors.New("HTTP 403 forbidden"),
			expected: true,
		},
		{
			name:     "401 status code",
			err:      errors.New("HTTP 401 unauthorized"),
			expected: true,
		},
		{
			name:     "SSRF error",
			err:      errors.New("SSRF attempt blocked"),
			expected: true,
		},
		{
			name:     "blocked error",
			err:      errors.New("request blocked by security policy"),
			expected: true,
		},
		{
			name:     "invalid URL",
			err:      errors.New("invalid URL format"),
			expected: true,
		},
		{
			name:     "malformed error",
			err:      errors.New("malformed request"),
			expected: true,
		},
		{
			name:     "connection refused - transient",
			err:      errors.New("connection refused"),
			expected: false,
		},
		{
			name:     "timeout - transient",
			err:      errors.New("request timeout"),
			expected: false,
		},
		{
			name:     "status 500 - transient",
			err:      errors.New("status 500 internal server error"),
			expected: false,
		},
		{
			name:     "file missing at every ref - permanent",
			err:      fmt.Errorf("failed to fetch job file: %w", &fileNotFoundError{file: "a.nomad.hcl", refs: []string{"main"}}),
			expected: true,
		},
		{
			name:     "unsupported host - permanent",
			err:      fmt.Errorf("wrapped: %w", errUnsupportedHost),
			expected: true,
		},
		{
			name:     "unexpected status 503 - transient",
			err:      errors.New("unexpected response status 503"),
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isPermanentError(tt.err)
			if result != tt.expected {
				t.Errorf("isPermanentError(%v) = %v, expected %v", tt.err, result, tt.expected)
			}
		})
	}
}
