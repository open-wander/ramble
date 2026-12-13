package cmd

import (
	"fmt"
	"os"
	"path/filepath"

	"rmbl/internal/nomad"

	"github.com/spf13/cobra"
)

var (
	jobValidateAddr string
)

var jobValidateCmd = &cobra.Command{
	Use:   "validate <jobfile>",
	Short: "Validate a job file",
	Long: `Validate a Wander or Nomad job file without submitting it.

Uses the wander CLI when it is installed, otherwise nomad.

Examples:
  ramble job validate ./app.nomad.hcl`,
	Args: cobra.ExactArgs(1),
	RunE: runJobValidate,
}

func init() {
	jobCmd.AddCommand(jobValidateCmd)

	jobValidateCmd.Flags().StringVar(&jobValidateAddr, "addr", "", "Cluster address (overrides WANDER_ADDR and NOMAD_ADDR)")
	jobValidateCmd.Flags().StringVar(&jobValidateAddr, "nomad-addr", "", "Same as --addr")
	_ = jobValidateCmd.Flags().MarkDeprecated("nomad-addr", "use --addr")
}

func runJobValidate(cmd *cobra.Command, args []string) error {
	jobFile := args[0]

	// Clean path to normalize
	cleanPath := filepath.Clean(jobFile)

	// G304: Path is explicitly provided by user via CLI argument.
	// This is intentional functionality - users choose which job files to validate.
	content, err := os.ReadFile(cleanPath) //#nosec G304 -- user-provided CLI path, intentional functionality
	if err != nil {
		return fmt.Errorf("failed to read job file: %w", err)
	}

	cli, err := nomad.FindCLI()
	if err != nil {
		return err
	}

	if err := cli.Validate(string(content), jobValidateAddr); err != nil {
		return err
	}

	fmt.Println("Job is valid!")
	return nil
}
