package cmd

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"rmbl/internal/cli/config"
	"rmbl/internal/nomad"
	"rmbl/internal/pack"
	"rmbl/internal/render"

	"github.com/spf13/cobra"
)

var (
	runRegistry string
	runVars     []string
	runVarFile  string
	runDryRun   bool
	runOutput   string
	runAddr     string
)

var packRunCmd = &cobra.Command{
	Use:   "run <pack>",
	Short: "Download and run a pack from the registry",
	Long: `Download a pack from the Ramble registry, render its templates, and submit the job to a Wander or Nomad cluster.

Uses the wander CLI when it is installed, otherwise nomad.

The pack can be specified as:
  - namespace/packname[@version] (from registry)
  - Local path (if starts with ./ or /)

Examples:
  ramble pack run user1/mysql
  ramble pack run user1/mysql@v1.0.0
  ramble pack run user1/mysql --var count=3 --var db_name=mydb
  ramble pack run ./my-local-pack
  ramble pack run user1/mysql --dry-run`,
	Args: cobra.ExactArgs(1),
	RunE: runPackRun,
}

func init() {
	packCmd.AddCommand(packRunCmd)

	packRunCmd.Flags().StringVarP(&runRegistry, "registry", "r", "", "Registry URL (uses default if not specified)")
	packRunCmd.Flags().StringArrayVarP(&runVars, "var", "v", nil, "Variable override (key=value)")
	packRunCmd.Flags().StringVar(&runVarFile, "var-file", "", "Variable file (HCL or JSON)")
	packRunCmd.Flags().BoolVar(&runDryRun, "dry-run", false, "Render and print without submitting")
	packRunCmd.Flags().StringVarP(&runOutput, "output", "o", "", "Write rendered job to file instead of submitting")
	packRunCmd.Flags().StringVar(&runAddr, "addr", "", "Cluster address (overrides WANDER_ADDR and NOMAD_ADDR)")
	packRunCmd.Flags().StringVar(&runAddr, "nomad-addr", "", "Same as --addr")
	_ = packRunCmd.Flags().MarkDeprecated("nomad-addr", "use --addr")
}

func runPackRun(cmd *cobra.Command, args []string) error {
	packRef := args[0]

	// Check if it's a local path
	isLocal := strings.HasPrefix(packRef, "./") || strings.HasPrefix(packRef, "/")

	var packPath string
	var metadata *packMetadata
	var err error

	if isLocal {
		// Local pack
		packPath = packRef
		if _, err := os.Stat(packPath); os.IsNotExist(err) {
			return fmt.Errorf("pack path does not exist: %s", packPath)
		}
	} else {
		// Remote pack from registry
		namespace, name, version := parsePackReference(packRef)
		if namespace == "" {
			return fmt.Errorf("namespace required: use namespace/packname format")
		}

		registryURL := runRegistry
		if registryURL == "" {
			cfg, _ := config.Load()
			registryURL = cfg.GetDefaultURL()
		}

		cache := pack.NewCache()
		client := pack.NewClient(registryURL)

		// Check if version specified
		if version == "" {
			// Get latest version from registry
			detail, err := client.GetPack(namespace, name)
			if err != nil {
				return fmt.Errorf("failed to get pack info: %w", err)
			}
			if len(detail.Versions) == 0 {
				return fmt.Errorf("no versions available for pack: %s/%s", namespace, name)
			}
			version = detail.Versions[0].Version
			fmt.Printf("Using latest version: %s\n", pack.Printable(version))
		}

		// Validate every component before any cache path or lookup uses it.
		if _, err := cache.PackPath(registryURL, namespace, name, version); err != nil {
			return err
		}

		// Check cache
		if cache.IsCached(registryURL, namespace, name, version) {
			var err error
			packPath, err = cache.Load(registryURL, namespace, name, version)
			if err != nil {
				return err
			}
			fmt.Printf("Using cached pack: %s\n", packPath)
		} else {
			// Get pack detail for download URL
			detail, err := client.GetPack(namespace, name)
			if err != nil {
				return fmt.Errorf("failed to get pack info: %w", err)
			}

			// Find version
			var downloadURL string
			for _, v := range detail.Versions {
				if v.Version == version {
					downloadURL = v.URL
					break
				}
			}
			if downloadURL == "" {
				return fmt.Errorf("version not found: %s", pack.Printable(version))
			}

			fmt.Printf("Downloading pack %s/%s@%s...\n", pack.Printable(namespace), pack.Printable(name), pack.Printable(version))
			packPath, err = cache.Store(registryURL, namespace, name, version, downloadURL)
			if err != nil {
				return fmt.Errorf("failed to download pack: %w", err)
			}
			fmt.Printf("Cached to: %s\n", packPath)
		}
	}

	// Load pack metadata
	metadata, err = loadPackMetadata(packPath)
	if err != nil {
		metadata = &packMetadata{}
	}

	// Load variables defaults from variables.hcl
	variables := make(map[string]any)
	varsPath := filepath.Join(filepath.Clean(packPath), "variables.hcl")
	if _, err := os.Stat(varsPath); err == nil {
		// G304: varsPath is derived from packPath which is either:
		// 1. User-provided CLI path (intentional functionality)
		// 2. Cache directory path (system-controlled)
		content, err := os.ReadFile(varsPath) //#nosec G304 -- user-provided CLI path or cached pack path
		if err == nil {
			if defs, err := parseVariablesSimple(string(content)); err == nil {
				maps.Copy(variables, defs)
			}
		}
	}

	// Load var file if specified
	if runVarFile != "" {
		fileVars, err := pack.ParseVarFile(runVarFile, metadata.Name)
		if err != nil {
			return fmt.Errorf("failed to load var file: %w", err)
		}
		maps.Copy(variables, fileVars)
	}

	// Parse CLI var flags
	for _, v := range runVars {
		key, val, err := pack.ParseVarFlag(v)
		if err != nil {
			return err
		}
		variables[key] = val
	}

	// Create render engine
	engine := render.NewEngine()
	engine.SetPackMetadata(metadata.Name, metadata.Description, metadata.Version)
	engine.SetVariables(variables)

	// Render the pack
	result, err := engine.RenderPack(packPath)
	if err != nil {
		return fmt.Errorf("failed to render pack: %w", err)
	}

	// Handle output modes
	if runOutput != "" {
		if err := os.WriteFile(runOutput, []byte(result), 0600); err != nil {
			return fmt.Errorf("failed to write output: %w", err)
		}
		fmt.Printf("Rendered job written to: %s\n", runOutput)
		return nil
	}

	if runDryRun {
		fmt.Println(pack.PrintableText(result))
		return nil
	}

	cli, err := nomad.FindCLI()
	if err != nil {
		return err
	}

	fmt.Printf("Submitting job with %s...\n", cli)
	return cli.Submit(result, runAddr)
}

// parsePackReference parses "namespace/name@version" into components
func parsePackReference(ref string) (namespace, name, version string) {
	// Handle version suffix
	if idx := strings.Index(ref, "@"); idx != -1 {
		version = ref[idx+1:]
		ref = ref[:idx]
	}

	// Handle namespace
	parts := strings.SplitN(ref, "/", 2)
	if len(parts) == 2 {
		namespace = parts[0]
		name = parts[1]
	} else {
		name = parts[0]
	}

	return
}
