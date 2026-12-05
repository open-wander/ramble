// Package update tells the CLI user about a newer release and about security
// advisories that affect the running version. The answer comes from the shared
// update service, never from GitHub directly.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/open-wander/updates/productfile"
	"github.com/open-wander/updates/updatecheck"

	"rmbl/internal/rambleupdate"
)

const (
	// GitHubRepo is the repository the release archives are downloaded from.
	GitHubRepo = "open-wander/ramble"
	// EnvNoUpdateCheck turns the update check off when set to any non-empty
	// value.
	EnvNoUpdateCheck = "RAMBLE_NO_UPDATE_CHECK"

	component  = "cli"
	dateFormat = "2006-01-02"
	// requestTimeout bounds the background request. The client has its own
	// limit; this keeps the goroutine from outliving a stalled connection.
	requestTimeout = 10 * time.Second
)

// Disabled reports whether the update check is turned off: by
// RAMBLE_NO_UPDATE_CHECK, or in CI, where nobody reads the notice.
func Disabled() bool {
	return updatecheck.Disabled(rambleupdate.Product, nil)
}

// enabled is the guard that runs before any disk or ID access. Development
// builds have no semantic version, so they are never checked.
func enabled(version string) bool {
	return !Disabled() && rambleupdate.ValidVersion(version)
}

// cacheFile is the on-disk cache: the UTC date of the last successful request
// and the product file it returned. The field names differ from the earlier
// GitHub-based cache so an old file reads as missing.
type cacheFile struct {
	Checked string          `json:"checked"`
	File    json.RawMessage `json:"file"`
}

type loadedCache struct {
	checked string
	file    *productfile.File
}

// checker holds everything that touches the outside world so tests can
// replace it.
type checker struct {
	client     *updatecheck.Client
	cachePath  string
	now        func() time.Time
	instanceID func() string
	goos       string
	exePath    func() string
}

// newChecker returns a checker wired to the real service and user cache
// directory. It returns nil when there is no cache directory: a shared
// fallback such as the temp directory could be poisoned by another user, so
// the check is skipped instead.
func newChecker(version string) *checker {
	dir, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(dir) {
		return nil
	}
	return &checker{
		client:     rambleupdate.NewClient(version),
		cachePath:  filepath.Join(dir, "ramble", "update-check.json"),
		now:        time.Now,
		instanceID: rambleupdate.CLIInstanceID,
		goos:       runtime.GOOS,
		exePath:    installedPath,
	}
}

// Report is what the user is told: a newer release, security advisories, or
// both.
type Report struct {
	res  *updatecheck.Result
	hint string
}

// Pending is an update check in progress. Start reads the cache straight away,
// so a cached security advisory is reported on every run; only the network
// request runs in the background.
type Pending struct {
	cached *Report
	ch     chan fetchResult
}

// fetchResult tells a failed request (ok false: keep the cached answer) from
// a successful one that found nothing to report (ok true, report nil), so a
// withdrawn advisory is not printed again from the old cache.
type fetchResult struct {
	report *Report
	ok     bool
}

// Start begins the update check for the given version. It returns nil when
// the check is disabled or the version is not a release.
func Start(version string) *Pending {
	if !enabled(version) {
		return nil
	}
	c := newChecker(version)
	if c == nil {
		return nil
	}
	return c.start(version)
}

func (c *checker) start(version string) *Pending {
	if !enabled(version) {
		return nil
	}
	cache := c.loadCache()
	p := &Pending{}
	if cache != nil {
		p.cached = c.evaluate(version, cache.file)
		if cache.checked == c.now().UTC().Format(dateFormat) {
			return p
		}
	}
	p.ch = make(chan fetchResult, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		p.ch <- c.fetch(ctx, version)
	}()
	return p
}

// Result returns the report to print, or nil. It never blocks: a request that
// has not finished is left behind and the cached answer is used.
func (p *Pending) Result() *Report {
	if p == nil {
		return nil
	}
	if p.ch != nil {
		select {
		case r := <-p.ch:
			if r.ok {
				return r.report
			}
		default:
		}
	}
	return p.cached
}

// fetch asks the service and caches the answer. On any failure ok is false
// and the cache is left as it was, so the next run tries again.
func (c *checker) fetch(ctx context.Context, version string) fetchResult {
	body, err := rambleupdate.BuildCheckBody(version, c.goos, runtime.GOARCH, rambleupdate.RoleCLI, c.instanceID())
	if err != nil {
		return fetchResult{}
	}
	file, err := c.client.CheckProduct(ctx, rambleupdate.Product, body)
	if err != nil {
		return fetchResult{}
	}
	c.saveCache(file)
	return fetchResult{report: c.evaluate(version, file), ok: true}
}

func (c *checker) evaluate(version string, file *productfile.File) *Report {
	res, err := updatecheck.Evaluate(file, version, component)
	if err != nil || (!res.UpdateAvailable && len(res.Notices) == 0) {
		return nil
	}
	return &Report{res: res, hint: upgradeHint(c.exePath(), c.goos, getDownloadURL(res.Latest))}
}

// loadCache returns the cached product file, or nil when the cache is missing,
// unreadable, in the old format or not a product file for Ramble.
func (c *checker) loadCache() *loadedCache {
	data, err := os.ReadFile(c.cachePath) // #nosec G304 -- the path is built from the user cache directory, not from input
	if err != nil {
		return nil
	}
	var cf cacheFile
	if err := json.Unmarshal(data, &cf); err != nil || len(cf.File) == 0 {
		return nil
	}
	if _, err := time.Parse(dateFormat, cf.Checked); err != nil {
		return nil
	}
	file, err := productfile.ParseLenient(rambleupdate.Product, cf.File)
	if err != nil {
		return nil
	}
	return &loadedCache{checked: cf.Checked, file: file}
}

// saveCache stores the product file with today's UTC date. The client returns
// the leniently parsed file rather than the raw reply, so that is what is
// kept; entries it dropped as invalid are already gone. The write is atomic
// because the process often exits while the goroutine is still writing.
func (c *checker) saveCache(file *productfile.File) {
	if file.Advisories == nil {
		file.Advisories = []productfile.Advisory{}
	}
	raw, err := json.Marshal(file)
	if err != nil {
		return
	}
	data, err := json.Marshal(cacheFile{Checked: c.now().UTC().Format(dateFormat), File: raw})
	if err != nil {
		return
	}
	dir := filepath.Dir(c.cachePath)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "update-check-*.tmp")
	if err != nil {
		return
	}
	// The cache is non-critical, so every failure below just abandons it.
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Chmod(tmp.Name(), 0600) != nil || os.Rename(tmp.Name(), c.cachePath) != nil {
		_ = os.Remove(tmp.Name())
	}
}

// Format returns the text to print on stderr, or "" when there is nothing to
// say. The upgrade hint appears once, at the end.
func (r *Report) Format() string {
	if r == nil || r.res == nil {
		return ""
	}
	var sb strings.Builder
	if r.res.UpdateAvailable {
		fmt.Fprintf(&sb, "\nA new version is available: %s (current: %s)\n", r.res.Latest, r.res.Running)
		fmt.Fprintf(&sb, "Release notes: %s\n", r.res.ReleaseNotesURL)
	}
	for _, n := range r.res.Notices {
		fmt.Fprintf(&sb, "\nSecurity advisory %s (%s) affects ramble %s\n", n.ID, n.Severity, r.res.Running)
		if n.Fixed != nil {
			fmt.Fprintf(&sb, "Fixed in: %s\n", *n.Fixed)
		} else {
			sb.WriteString("No fixed release yet\n")
		}
		fmt.Fprintf(&sb, "%s\n", n.URL)
	}
	if sb.Len() == 0 {
		return ""
	}
	sb.WriteString("\nTo update:\n")
	sb.WriteString(r.hint)
	return sb.String()
}

func getDownloadURL(version string) string {
	var arch string
	switch runtime.GOARCH {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "arm64"
	default:
		arch = runtime.GOARCH
	}

	var os string
	var ext string
	switch runtime.GOOS {
	case "darwin":
		os = "Darwin"
		ext = "tar.gz"
	case "linux":
		os = "Linux"
		ext = "tar.gz"
	case "windows":
		os = "Windows"
		ext = "zip"
	default:
		os = runtime.GOOS
		ext = "tar.gz"
	}

	return fmt.Sprintf(
		"https://github.com/%s/releases/latest/download/ramble_%s_%s.%s",
		GitHubRepo, os, arch, ext,
	)
}

// installedPath returns the running binary's path with symlinks resolved, so
// a Homebrew install shows its Caskroom or Cellar path. Empty on error.
func installedPath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved
	}
	return exe
}

// upgradeHint returns the upgrade instructions for a binary at exePath:
// brew for a Homebrew install, otherwise the release archive.
func upgradeHint(exePath, goos, downloadURL string) string {
	slashed := filepath.ToSlash(exePath)
	if strings.Contains(slashed, "/Caskroom/") || strings.Contains(slashed, "/Cellar/") {
		return "  brew upgrade ramble\n"
	}
	switch goos {
	case "darwin", "linux":
		return fmt.Sprintf("  curl -L %s | tar xz\n  sudo mv ramble /usr/local/bin/\n", downloadURL)
	case "windows":
		return fmt.Sprintf("  Download: %s\n", downloadURL)
	}
	return fmt.Sprintf("  %s\n", downloadURL)
}
