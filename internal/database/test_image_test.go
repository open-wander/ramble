package database

import "testing"

func TestPostgresImageSelection(t *testing.T) {
	tests := []struct {
		name, env, want string
	}{
		{"default", "", defaultTestPostgresImage},
		{"override", "postgres:15-alpine", "postgres:15-alpine"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("RAMBLE_TEST_POSTGRES_IMAGE", tt.env)
			if got := TestPostgresImage(); got != tt.want {
				t.Errorf("TestPostgresImage() = %q, want %q", got, tt.want)
			}
		})
	}
}
