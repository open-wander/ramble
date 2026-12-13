// Package nomad submits jobs to a Wander or HashiCorp Nomad cluster through
// the orchestrator's own CLI.
package nomad

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CLI is the orchestrator binary that runs, validates and plans jobs.
type CLI string

const (
	// Wander is preferred: it accepts the same job files and NOMAD_* settings.
	Wander CLI = "wander"
	Nomad  CLI = "nomad"
)

// FindCLI returns wander when it is in PATH, otherwise nomad.
func FindCLI() (CLI, error) {
	for _, c := range []CLI{Wander, Nomad} {
		if _, err := exec.LookPath(string(c)); err == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("neither wander nor nomad was found in PATH; install Wander from https://openwander.org/wander/")
}

// validateTempFilePath ensures the file path is within the system temp directory
// to prevent path injection attacks
func validateTempFilePath(path string) error {
	cleanPath := filepath.Clean(path)
	tempDir := filepath.Clean(os.TempDir())
	if !strings.HasPrefix(cleanPath, tempDir+string(os.PathSeparator)) {
		return fmt.Errorf("file path %q is outside temp directory", path)
	}
	return nil
}

// writeJobFile writes the job to a temp file and returns its validated path.
// The caller removes the file.
func writeJobFile(jobHCL string) (string, error) {
	tmpFile, err := os.CreateTemp("", "ramble-job-*.nomad.hcl")
	if err != nil {
		return "", fmt.Errorf("failed to create temp file: %w", err)
	}
	if _, err := tmpFile.WriteString(jobHCL); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpFile.Name())
		return "", fmt.Errorf("failed to write job file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpFile.Name())
		return "", fmt.Errorf("failed to close job file: %w", err)
	}
	tmpPath := filepath.Clean(tmpFile.Name())
	if err := validateTempFilePath(tmpPath); err != nil {
		_ = os.Remove(tmpFile.Name())
		return "", err
	}
	return tmpPath, nil
}

// command builds `<cli> job <sub> <path>`. addr, when set, is passed as both
// WANDER_ADDR and NOMAD_ADDR, so it wins over either in the environment.
func (c CLI) command(sub, path, addr string) (*exec.Cmd, error) {
	switch sub {
	case "run", "validate", "plan":
	default:
		return nil, fmt.Errorf("unsupported job subcommand %q", sub)
	}
	var cmd *exec.Cmd
	switch c {
	case Wander:
		cmd = exec.Command("wander", "job", sub, path) //#nosec G204,G702 -- executable is fixed, subcommand is checked above, path is a validated temp file
	case Nomad:
		cmd = exec.Command("nomad", "job", sub, path) //#nosec G204,G702 -- executable is fixed, subcommand is checked above, path is a validated temp file
	default:
		return nil, fmt.Errorf("unsupported orchestrator %q", c)
	}
	cmd.Env = os.Environ()
	if addr != "" {
		cmd.Env = append(cmd.Env, "WANDER_ADDR="+addr, "NOMAD_ADDR="+addr)
	}
	return cmd, nil
}

// Submit runs the job, streaming the CLI's output.
func (c CLI) Submit(jobHCL, addr string) error {
	path, err := writeJobFile(jobHCL)
	if err != nil {
		return err
	}
	defer os.Remove(path)

	cmd, err := c.command("run", path, addr)
	if err != nil {
		return err
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s job run failed: %w", c, err)
	}
	return nil
}

// Validate checks the job without submitting it.
func (c CLI) Validate(jobHCL, addr string) error {
	path, err := writeJobFile(jobHCL)
	if err != nil {
		return err
	}
	defer os.Remove(path)

	cmd, err := c.command("validate", path, addr)
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("validation failed: %s", stderr.String())
	}
	return nil
}

// Plan shows what running the job would change.
func (c CLI) Plan(jobHCL, addr string) (string, error) {
	path, err := writeJobFile(jobHCL)
	if err != nil {
		return "", err
	}
	defer os.Remove(path)

	cmd, err := c.command("plan", path, addr)
	if err != nil {
		return "", err
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// plan exits 1 when there are changes, which is not an error.
	_ = cmd.Run()
	if stderr.Len() > 0 {
		return "", fmt.Errorf("plan failed: %s", stderr.String())
	}
	return stdout.String(), nil
}
