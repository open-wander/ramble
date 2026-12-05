// Package rambleupdate holds Ramble's side of the shared update check: the
// request body, the anonymous instance ID and the client. The CLI and the
// server both build on it.
package rambleupdate

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/open-wander/updates/updatecheck"
)

const (
	// Product is the product name the update service knows Ramble by.
	Product = "ramble"
	// RoleCLI and RoleServer are the two roles the service accepts.
	RoleCLI    = "cli"
	RoleServer = "server"
)

// semverRE is strict semantic versioning without build metadata. The shared
// module's parser is internal, so this mirrors it: the service rejects
// shorthand such as "1.2" and numeric prereleases with a leading zero.
var semverRE = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-(0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*))*)?$`)

// ValidVersion reports whether the version, once normalised, is a strict
// semantic version. Development builds are not, so callers can skip them
// before doing any network or disk work.
func ValidVersion(v string) bool {
	return semverRE.MatchString(updatecheck.NormaliseVersion(v))
}

type checkBody struct {
	Version    string `json:"version"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	Role       string `json:"role"`
	InstanceID string `json:"instance_id,omitempty"`
}

// BuildCheckBody encodes the request for the update service. The service
// rejects unknown fields and bodies over 1 KiB, so only the fixed set below
// is ever sent. An empty id leaves instance_id out.
func BuildCheckBody(version, goos, goarch, role, id string) ([]byte, error) {
	if role != RoleCLI && role != RoleServer {
		return nil, fmt.Errorf("invalid update check role %q", role)
	}
	if !ValidVersion(version) {
		return nil, errors.New("version is not a semantic version")
	}
	if id != "" && !ValidInstanceID(id) {
		return nil, errors.New("invalid instance ID")
	}
	b, err := json.Marshal(checkBody{
		Version:    updatecheck.NormaliseVersion(version),
		OS:         mapOS(goos),
		Arch:       mapArch(goarch),
		Role:       role,
		InstanceID: id,
	})
	if err != nil {
		return nil, fmt.Errorf("encode update check body: %w", err)
	}
	return b, nil
}

func mapOS(goos string) string {
	switch goos {
	case "linux", "darwin", "windows", "freebsd":
		return goos
	}
	return "other"
}

func mapArch(goarch string) string {
	switch goarch {
	case "amd64", "arm64", "arm":
		return goarch
	}
	return "other"
}
