package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"rmbl/internal/cli/config"
	"rmbl/internal/nomad"
	"rmbl/internal/pack"

	"github.com/spf13/cobra"
)

var (
	jobRunAddr     string
	jobRunRegistry string
	jobRunDryRun   bool
)

var jobRunCmd = &cobra.Command{
	Use:   "run <jobfile>",
	Short: "Run a job file",
	Long: `Submit a job file to a Wander or Nomad cluster.

Uses the wander CLI when it is installed, otherwise nomad.

The job can be specified as:
  - Local file path (e.g., ./app.nomad.hcl)
  - Registry reference (e.g., namespace/jobname)

Examples:
  ramble job run ./app.nomad.hcl
  ramble job run user1/my-job
  ramble job run ./app.nomad.hcl --addr http://localhost:4646`,
	Args: cobra.ExactArgs(1),
	RunE: runJobRun,
}

func init() {
	jobCmd.AddCommand(jobRunCmd)

	jobRunCmd.Flags().StringVar(&jobRunAddr, "addr", "", "Cluster address (overrides WANDER_ADDR and NOMAD_ADDR)")
	jobRunCmd.Flags().StringVar(&jobRunAddr, "nomad-addr", "", "Same as --addr")
	_ = jobRunCmd.Flags().MarkDeprecated("nomad-addr", "use --addr")
	jobRunCmd.Flags().StringVarP(&jobRunRegistry, "registry", "r", "", "Registry URL (uses default if not specified)")
	jobRunCmd.Flags().BoolVar(&jobRunDryRun, "dry-run", false, "Print job content without submitting")
}

func runJobRun(cmd *cobra.Command, args []string) error {
	jobRef := args[0]

	var jobContent string

	// Check if it's a local file
	if _, err := os.Stat(jobRef); err == nil {
		// Local file - clean path to normalize
		cleanPath := filepath.Clean(jobRef)

		// G304: Path is explicitly provided by user via CLI argument.
		// This is intentional functionality - users choose which job files to run.
		content, err := os.ReadFile(cleanPath) //#nosec G304 -- user-provided CLI path, intentional functionality
		if err != nil {
			return fmt.Errorf("failed to read job file: %w", err)
		}
		jobContent = string(content)
	} else if strings.Contains(jobRef, "/") && !strings.HasPrefix(jobRef, "/") {
		// Registry reference: namespace/jobname
		parts := strings.SplitN(jobRef, "/", 2)
		namespace := parts[0]
		name := parts[1]

		// Handle version suffix
		version := ""
		if idx := strings.Index(name, "@"); idx != -1 {
			version = name[idx+1:]
			name = name[:idx]
		}

		registryURL := jobRunRegistry
		if registryURL == "" {
			cfg, _ := config.Load()
			registryURL = cfg.GetDefaultURL()
		}

		client := pack.NewClient(registryURL)
		content, err := client.GetRawContent(namespace, name, version)
		if err != nil {
			return fmt.Errorf("failed to fetch job from registry: %w", err)
		}
		jobContent = content
	} else {
		return fmt.Errorf("job file not found: %s", jobRef)
	}

	if jobRunDryRun {
		fmt.Println(pack.PrintableText(jobContent))
		return nil
	}

	cli, err := nomad.FindCLI()
	if err != nil {
		return err
	}

	fmt.Printf("Submitting job with %s...\n", cli)
	return cli.Submit(jobContent, jobRunAddr)
}
