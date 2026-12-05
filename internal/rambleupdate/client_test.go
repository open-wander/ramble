package rambleupdate

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/open-wander/updates/updatecheck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewClient(t *testing.T) {
	c := NewClient("v0.6.2+abc")
	assert.Equal(t, "Ramble/0.6.2", c.UserAgent)
	assert.Equal(t, updatecheck.DefaultBaseURL, c.BaseURL)
}

func TestNewClientSendsCheck(t *testing.T) {
	var gotUA, gotPath, gotBody string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA, gotPath = r.Header.Get("User-Agent"), r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		http.Error(w, "stop", http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := NewClient("v0.6.2")
	c.BaseURL = srv.URL
	c.HTTPClient = srv.Client()

	body, err := BuildCheckBody("v0.6.2", "linux", "amd64", RoleCLI, "")
	require.NoError(t, err)
	_, err = c.CheckProduct(context.Background(), Product, body)
	require.Error(t, err)

	assert.Equal(t, "Ramble/0.6.2", gotUA)
	assert.Equal(t, "/v1/ramble/check", gotPath)
	assert.Equal(t, string(body), gotBody)
}
