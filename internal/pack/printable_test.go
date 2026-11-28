package pack

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPrintable(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"clear screen", "a\x1b[2Jb", "a[2Jb"},
		{"osc 52 clipboard", "x\x1b]52;c;ZXZpbA==\x07y", "x]52;c;ZXZpbA==y"},
		{"bare bel", "a\ab", "ab"},
		{"c1 csi", "a\u009b31mb", "a31mb"},
		{"del", "a\x7fb", "ab"},
		{"newline and tab dropped", "a\nb\tc\rd", "abcd"},
		{"plain unicode kept", "café 日本 ✓", "café 日本 ✓"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Printable(tt.in))
		})
	}
}

func TestPrintableText(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"clear screen", "a\x1b[2Jb", "a[2Jb"},
		{"osc 52 clipboard", "x\x1b]52;c;ZXZpbA==\x07y", "x]52;c;ZXZpbA==y"},
		{"bare bel", "a\ab", "ab"},
		{"c1 csi", "a\u009b31mb", "a31mb"},
		{"del", "a\x7fb", "ab"},
		{"newline and tab kept", "a\nb\tc", "a\nb\tc"},
		{"carriage return dropped", "a\rb", "ab"},
		{"plain unicode kept", "café 日本 ✓", "café 日本 ✓"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, PrintableText(tt.in))
		})
	}
}
