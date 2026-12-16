package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/hashicorp/hcl/v2/hclsimple"
	"rmbl/internal/security"
	"rmbl/internal/services/logger"
)

type Flash struct {
	Type    string
	Message string
}

// wantsJSON checks if the client prefers JSON response based on Accept header
func wantsJSON(c *fiber.Ctx) bool {
	accept := c.Get("Accept")
	// Check for explicit JSON preference
	if strings.Contains(accept, "application/json") {
		return true
	}
	// If no Accept header or accepts anything, default to HTML for browsers
	return false
}

// escapeLikeString escapes special wildcard characters in LIKE/ILIKE queries
// to prevent SQL injection via wildcard abuse
func escapeLikeString(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "%", "\\%")
	s = strings.ReplaceAll(s, "_", "\\_")
	return s
}

// iEq returns a case-insensitive equality clause for an exact-name lookup.
// ILIKE would treat _ and % in the value as wildcards. Pass constant column
// names only; chain further Where calls rather than concatenating.
func iEq(col string) string {
	return "LOWER(" + col + ") = LOWER(?)"
}

func SetFlash(c *fiber.Ctx, flashType, message string) {
	sess, err := Store.Get(c)
	if err != nil {
		return
	}
	sess.Set("flash_type", flashType)
	sess.Set("flash_message", message)
	if err := sess.Save(); err != nil {
		logger.FromContext(c.UserContext()).Error("session.save_failed", logger.Err(err), slog.String("op", "set_flash"))
	}
}

type PackMetadata struct {
	Pack struct {
		Name        string `hcl:"name"`
		Description string `hcl:"description"`
		Version     string `hcl:"version"`
	} `hcl:"pack,block"`
}

func parsePackMetadata(content string) (*PackMetadata, error) {
	var metadata PackMetadata
	err := hclsimple.Decode("metadata.hcl", []byte(content), nil, &metadata)
	if err != nil {
		return nil, err
	}
	return &metadata, nil
}

type PackVariable struct {
	Name        string `hcl:"name,label" json:"name"`
	Description string `hcl:"description,optional" json:"description"`
}

type VariablesConfig struct {
	Variables []PackVariable `hcl:"variable,block"`
}

func parsePackVariables(content string) ([]PackVariable, error) {
	var config VariablesConfig
	err := hclsimple.Decode("variables.hcl", []byte(content), nil, &config)
	if err != nil {
		return nil, err
	}
	return config.Variables, nil
}

// MaxRemoteFileBytes is the maximum number of bytes accepted from any remote
// file fetch (README, LICENSE, metadata, variables, job files). Downloads
// exceeding this limit are rejected with an error; no partial content is
// returned or stored.
const MaxRemoteFileBytes = 1 << 20 // 1 MiB

// maxAPIResponseBytes caps the body read from any GitHub/GitLab JSON API
// response before it is passed to json.Decoder. 10 MiB is generous enough
// for large tag lists (thousands of semver tags) and full directory-tree
// listings from large monorepos, while still bounding worst-case memory
// consumption from a malicious or runaway API endpoint.
const maxAPIResponseBytes = 10 << 20 // 10 MiB

// readLimited reads up to MaxRemoteFileBytes from r. It uses io.LimitReader
// with a capacity of MaxRemoteFileBytes+1 so that a body of exactly
// MaxRemoteFileBytes is accepted (len == Max) while a body of MaxRemoteFileBytes+1
// bytes triggers the explicit length check and is rejected (len == Max+1).
// The caller is responsible for closing the underlying reader.
func readLimited(r io.Reader) (string, error) {
	limited := io.LimitReader(r, MaxRemoteFileBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return "", fmt.Errorf("failed to read response body: %w", err)
	}
	if len(body) > MaxRemoteFileBytes {
		return "", fmt.Errorf("remote file blocked: exceeds maximum allowed size of %d bytes", MaxRemoteFileBytes)
	}
	return string(body), nil
}

// errUnsupportedHost is returned for a repository that is on neither
// github.com nor gitlab.com.
var errUnsupportedHost = errors.New("unsupported repository host: only github.com and gitlab.com are supported")

// fileNotFoundError reports a file that is missing at every ref tried.
type fileNotFoundError struct {
	file string
	refs []string
}

func (e *fileNotFoundError) Error() string {
	return fmt.Sprintf("%s not found in the repository (tried %s)", e.file, strings.Join(e.refs, ", "))
}

// fileGetter is the part of *http.Client that fetchFirst uses.
type fileGetter interface {
	Get(url string) (*http.Response, error)
}

// downloadFile fetches fileName from the main or master branch.
func downloadFile(repoURL string, fileName string) (string, error) {
	return downloadFileAt(repoURL, fileName, "")
}

// downloadFileAt fetches fileName from a GitHub or GitLab repository. A usable
// ref (a version tag) is tried first, then the main and master branches.
func downloadFileAt(repoURL, fileName, ref string) (string, error) {
	if repoURL == "" || fileName == "" {
		return "", nil
	}

	repoURL = strings.TrimSuffix(repoURL, ".git")
	repoURL = strings.TrimSuffix(repoURL, "/")

	refs := candidateRefs(ref)
	urls, err := rawFileURLs(repoURL, fileName, refs)
	if err != nil {
		return "", err
	}

	// Create SSRF-protected client
	cfg := security.SSRFConfig{
		AllowedHosts: security.DefaultAllowedHosts(),
		MaxRedirects: 3,
		Timeout:      30 * time.Second,
	}
	client, err := security.NewProtectedClient(cfg)
	if err != nil {
		return "", fmt.Errorf("failed to create protected client: %w", err)
	}

	content, found, err := fetchFirst(client, urls)
	if err != nil {
		return "", err
	}
	if !found {
		return "", &fileNotFoundError{file: fileName, refs: refs}
	}
	return content, nil
}

// candidateRefs lists the refs to try in order: ref when it is a plausible tag
// or branch name, then main and master.
func candidateRefs(ref string) []string {
	refs := []string{"main", "master"}
	if ref == "main" || ref == "master" || !validRef(ref) {
		return refs
	}
	return append([]string{ref}, refs...)
}

// validRef accepts tag and branch names built from letters, digits and . _ / + -.
// Anything else (including "..", which could step out of the repository path)
// is skipped, and the fetch falls back to the default branches.
func validRef(ref string) bool {
	if ref == "" || len(ref) > 255 || strings.Contains(ref, "..") ||
		strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, "-") || strings.HasSuffix(ref, "/") {
		return false
	}
	for _, r := range ref {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("._/+-", r):
		default:
			return false
		}
	}
	return true
}

// rawFileURLs returns the raw-file URL of fileName at each ref.
func rawFileURLs(repoURL, fileName string, refs []string) ([]string, error) {
	var urls []string
	switch {
	case strings.Contains(repoURL, "github.com"):
		baseURL := strings.Replace(repoURL, "github.com", "raw.githubusercontent.com", 1)
		for _, ref := range refs {
			urls = append(urls, fmt.Sprintf("%s/%s/%s", baseURL, ref, fileName))
		}
	case strings.Contains(repoURL, "gitlab.com"):
		// Extract path: https://gitlab.com/owner/repo -> owner/repo
		parts := strings.Split(repoURL, "gitlab.com/")
		if len(parts) < 2 {
			return nil, fmt.Errorf("invalid gitlab url")
		}
		projectPath := strings.ReplaceAll(parts[1], "/", "%2F")
		fileNameEncoded := strings.ReplaceAll(fileName, "/", "%2F")
		for _, ref := range refs {
			urls = append(urls, fmt.Sprintf("https://gitlab.com/api/v4/projects/%s/repository/files/%s/raw?ref=%s",
				projectPath, fileNameEncoded, url.QueryEscape(ref)))
		}
	default:
		return nil, errUnsupportedHost
	}
	return urls, nil
}

// fetchFirst returns the body of the first URL that answers 200. found is
// false when every URL answered 404. Any other failure is returned as an error
// so the caller retries; the error never contains the URL, which may carry
// credentials.
func fetchFirst(client fileGetter, urls []string) (content string, found bool, err error) {
	var transient error
	for _, u := range urls {
		resp, getErr := client.Get(u)
		if getErr != nil {
			transient = fmt.Errorf("request failed: %w", getErr)
			continue
		}
		switch resp.StatusCode {
		case http.StatusOK:
			content, err = readLimited(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				return "", false, err
			}
			return content, true, nil
		case http.StatusNotFound:
			_ = resp.Body.Close()
		default:
			_ = resp.Body.Close()
			transient = fmt.Errorf("unexpected response status %d", resp.StatusCode)
		}
	}
	if transient != nil {
		return "", false, transient
	}
	return "", false, nil
}

type GitLabProject struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	TagList     []string `json:"tag_list"`
}

type GitHubRepo struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Topics      []string `json:"topics"`
	License     struct {
		SpdxID string `json:"spdx_id"`
	} `json:"license"`
}

func fetchGitHubMetadata(repoURL string, token string) (*GitHubRepo, error) {
	// Extract owner/repo from https://github.com/owner/repo
	repoURL = strings.TrimSuffix(repoURL, ".git")
	parts := strings.Split(repoURL, "github.com/")
	if len(parts) < 2 {
		return nil, fmt.Errorf("invalid github url")
	}
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s", parts[1])

	cfg := security.SSRFConfig{
		AllowedHosts: security.DefaultAllowedHosts(),
		MaxRedirects: 3,
		Timeout:      30 * time.Second,
	}
	client, err := security.NewProtectedClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create protected client: %w", err)
	}

	req, err := http.NewRequest("GET", apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "RMBL-Registry")
	if token != "" {
		req.Header.Set("Authorization", "token "+token)
	}

	resp, err := client.Do(req) // #nosec G704 -- URL constructed from validated github.com host, client is SSRF-protected
	if err != nil {
		return nil, fmt.Errorf("failed to fetch github metadata: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("failed to fetch github metadata: status %d", resp.StatusCode)
	}

	var repo GitHubRepo
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIResponseBytes)).Decode(&repo); err != nil {
		return nil, err
	}
	return &repo, nil
}

func fetchGitHubLatestTag(repoURL string, token string) (string, error) {
	repoURL = strings.TrimSuffix(repoURL, ".git")
	parts := strings.Split(repoURL, "github.com/")
	if len(parts) < 2 {
		return "", fmt.Errorf("invalid github url")
	}
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/tags", parts[1])

	cfg := security.SSRFConfig{
		AllowedHosts: security.DefaultAllowedHosts(),
		MaxRedirects: 3,
		Timeout:      30 * time.Second,
	}
	client, err := security.NewProtectedClient(cfg)
	if err != nil {
		return "", fmt.Errorf("failed to create protected client: %w", err)
	}

	req, err := http.NewRequest("GET", apiURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "RMBL-Registry")
	if token != "" {
		req.Header.Set("Authorization", "token "+token)
	}

	resp, err := client.Do(req) // #nosec G704 -- URL constructed from validated github.com host, client is SSRF-protected
	if err != nil {
		return "", fmt.Errorf("failed to fetch github tags: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("failed to fetch github tags: status %d", resp.StatusCode)
	}

	type GitHubTag struct {
		Name string `json:"name"`
	}
	var tags []GitHubTag
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIResponseBytes)).Decode(&tags); err != nil {
		return "", err
	}
	if len(tags) == 0 {
		return "", fmt.Errorf("no tags found")
	}
	return tags[0].Name, nil
}

func fetchGitHubJobFile(repoURL string, token string) (string, error) {
	repoURL = strings.TrimSuffix(repoURL, ".git")
	parts := strings.Split(repoURL, "github.com/")
	if len(parts) < 2 {
		return "", fmt.Errorf("invalid github url")
	}
	// We'll check the default branch tree
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/contents", parts[1])

	cfg := security.SSRFConfig{
		AllowedHosts: security.DefaultAllowedHosts(),
		MaxRedirects: 3,
		Timeout:      30 * time.Second,
	}
	client, err := security.NewProtectedClient(cfg)
	if err != nil {
		return "", fmt.Errorf("failed to create protected client: %w", err)
	}

	req, err := http.NewRequest("GET", apiURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "RMBL-Registry")
	if token != "" {
		req.Header.Set("Authorization", "token "+token)
	}

	resp, err := client.Do(req) // #nosec G704 -- URL constructed from validated github.com host, client is SSRF-protected
	if err != nil {
		return "", fmt.Errorf("failed to fetch github contents: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("failed to fetch github contents: status %d", resp.StatusCode)
	}

	type GitHubContent struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	var contents []GitHubContent
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIResponseBytes)).Decode(&contents); err != nil {
		return "", err
	}

	for _, item := range contents {
		if item.Type == "file" && (strings.HasSuffix(item.Name, ".nomad.hcl") || strings.HasSuffix(item.Name, ".nomad")) {
			return item.Name, nil
		}
	}
	return "", fmt.Errorf("no nomad file found")
}

func fetchGitLabMetadata(repoURL string, token string) (*GitLabProject, error) {
	parts := strings.Split(repoURL, "gitlab.com/")
	if len(parts) < 2 {
		return nil, fmt.Errorf("invalid gitlab url")
	}
	projectPath := strings.ReplaceAll(strings.TrimSuffix(parts[1], ".git"), "/", "%2F")
	apiURL := fmt.Sprintf("https://gitlab.com/api/v4/projects/%s", projectPath)

	cfg := security.SSRFConfig{
		AllowedHosts: security.DefaultAllowedHosts(),
		MaxRedirects: 3,
		Timeout:      30 * time.Second,
	}
	client, err := security.NewProtectedClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create protected client: %w", err)
	}

	req, err := http.NewRequest("GET", apiURL, nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := client.Do(req) // #nosec G704 -- URL constructed from validated gitlab.com host, client is SSRF-protected
	if err != nil {
		return nil, fmt.Errorf("failed to fetch gitlab metadata: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("failed to fetch gitlab metadata: status %d", resp.StatusCode)
	}

	var project GitLabProject
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIResponseBytes)).Decode(&project); err != nil {
		return nil, err
	}
	return &project, nil
}

func fetchGitLabLatestTag(repoURL string, token string) (string, error) {
	parts := strings.Split(repoURL, "gitlab.com/")
	if len(parts) < 2 {
		return "", fmt.Errorf("invalid gitlab url")
	}
	projectPath := strings.ReplaceAll(strings.TrimSuffix(parts[1], ".git"), "/", "%2F")
	apiURL := fmt.Sprintf("https://gitlab.com/api/v4/projects/%s/repository/tags", projectPath)

	cfg := security.SSRFConfig{
		AllowedHosts: security.DefaultAllowedHosts(),
		MaxRedirects: 3,
		Timeout:      30 * time.Second,
	}
	client, err := security.NewProtectedClient(cfg)
	if err != nil {
		return "", fmt.Errorf("failed to create protected client: %w", err)
	}

	req, err := http.NewRequest("GET", apiURL, nil)
	if err != nil {
		return "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := client.Do(req) // #nosec G704 -- URL constructed from validated gitlab.com host, client is SSRF-protected
	if err != nil {
		return "", fmt.Errorf("failed to fetch gitlab tags: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("failed to fetch gitlab tags: status %d", resp.StatusCode)
	}

	type GitLabTag struct {
		Name string `json:"name"`
	}
	var tags []GitLabTag
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIResponseBytes)).Decode(&tags); err != nil {
		return "", err
	}
	if len(tags) == 0 {
		return "", fmt.Errorf("no tags found")
	}
	return tags[0].Name, nil
}

func fetchGitLabJobFile(repoURL string, token string) (string, error) {
	parts := strings.Split(repoURL, "gitlab.com/")
	if len(parts) < 2 {
		return "", fmt.Errorf("invalid gitlab url")
	}
	projectPath := strings.ReplaceAll(strings.TrimSuffix(parts[1], ".git"), "/", "%2F")
	apiURL := fmt.Sprintf("https://gitlab.com/api/v4/projects/%s/repository/tree", projectPath)

	cfg := security.SSRFConfig{
		AllowedHosts: security.DefaultAllowedHosts(),
		MaxRedirects: 3,
		Timeout:      30 * time.Second,
	}
	client, err := security.NewProtectedClient(cfg)
	if err != nil {
		return "", fmt.Errorf("failed to create protected client: %w", err)
	}

	req, err := http.NewRequest("GET", apiURL, nil)
	if err != nil {
		return "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := client.Do(req) // #nosec G704 -- URL constructed from validated gitlab.com host, client is SSRF-protected
	if err != nil {
		return "", fmt.Errorf("failed to fetch gitlab tree: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("failed to fetch gitlab tree: status %d", resp.StatusCode)
	}

	type GitLabTreeItem struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	var tree []GitLabTreeItem
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIResponseBytes)).Decode(&tree); err != nil {
		return "", err
	}

	for _, item := range tree {
		if item.Type == "blob" && (strings.HasSuffix(item.Name, ".nomad.hcl") || strings.HasSuffix(item.Name, ".nomad")) {
			return item.Name, nil
		}
	}
	return "", fmt.Errorf("no nomad file found")
}
