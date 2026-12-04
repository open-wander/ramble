package rambleupdate

import "github.com/open-wander/updates/updatecheck"

// NewClient returns a client for the update service. Tests override BaseURL
// and HTTPClient on the result; there is deliberately no environment override.
func NewClient(version string) *updatecheck.Client {
	return &updatecheck.Client{
		BaseURL:   updatecheck.DefaultBaseURL,
		UserAgent: "Ramble/" + updatecheck.NormaliseVersion(version),
	}
}
