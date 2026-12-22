package database

import (
	"cmp"
	"os"
)

// defaultTestPostgresImage is the newest supported PostgreSQL. CI also runs the
// database tests on the oldest version named in SELF-HOSTING.md.
const defaultTestPostgresImage = "postgres:19-alpine"

// TestPostgresImage returns the PostgreSQL image for tests.
// RAMBLE_TEST_POSTGRES_IMAGE overrides the default.
func TestPostgresImage() string {
	return cmp.Or(os.Getenv("RAMBLE_TEST_POSTGRES_IMAGE"), defaultTestPostgresImage)
}
