package rambleupdate

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"rmbl/internal/cli/config"
)

// EnvNoUsageID turns off the anonymous instance ID when set to any non-empty
// value. The update check itself still runs, without counting.
const EnvNoUsageID = "RAMBLE_NO_USAGE_ID"

const idFileName = "instance-id"

var instanceIDRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidInstanceID reports whether id is 32 lowercase hex characters.
func ValidInstanceID(id string) bool {
	return instanceIDRE.MatchString(id)
}

// NewInstanceID returns a random 128-bit ID as 32 lowercase hex characters.
func NewInstanceID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate instance ID: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// UsageIDDisabled reports whether the user opted out of the instance ID.
func UsageIDDisabled() bool {
	return os.Getenv(EnvNoUsageID) != ""
}

// CLIInstanceID returns the CLI's persistent instance ID from the config
// directory, creating it on first use. It returns "" when the user opted out
// or the ID cannot be stored.
func CLIInstanceID() string {
	return instanceIDAt(config.Dir(), os.LookupEnv)
}

// instanceIDAt does the work for CLIInstanceID. The opt-out is checked before
// any filesystem call so an opted-out user never has a file created or read.
//
// A new ID is returned only once it is on disk: an ID that is regenerated on
// every run would inflate the counts. Two processes starting together on a
// fresh machine may each write; the rename is atomic, so the file always holds
// one complete ID, and the loser's ID is simply replaced.
func instanceIDAt(dir string, lookup func(string) (string, bool)) string {
	if v, _ := lookup(EnvNoUsageID); v != "" {
		return ""
	}
	// A relative directory means the home directory was not found; writing
	// there would drop the file into the working directory.
	if !filepath.IsAbs(dir) {
		return ""
	}
	path := filepath.Join(dir, idFileName)
	if id := readID(path); id != "" {
		return id
	}
	id, err := NewInstanceID()
	if err != nil {
		return ""
	}
	if err := writeID(dir, path, id); err != nil {
		return ""
	}
	return id
}

func readID(path string) string {
	f, err := os.Open(path) //#nosec G304 -- path is the CLI config dir, not user input
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil {
		return ""
	}
	if id := strings.TrimSpace(string(data)); ValidInstanceID(id) {
		return id
	}
	return ""
}

func writeID(dir, path, id string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, idFileName+".*") // created with mode 0600
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.WriteString(id + "\n"); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
