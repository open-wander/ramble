# CLI Overview

The Ramble CLI lets you discover, render, and run Nomad packs directly from the command line.

## Installation

See [Getting Started](/docs/getting-started) for installation instructions.

## Configuration

Ramble stores its configuration in `~/.config/ramble/config.json`.

### Default Registry

The default Ramble registry is pre-configured:

```json
{
  "default_registry": "ramble",
  "registries": {
    "ramble": {
      "url": "https://ramble.openwander.org"
    }
  }
}
```

### Adding Registries

```bash
# Add a new registry
ramble registry add myregistry https://my-registry.example.com

# Add with a default namespace
ramble registry add myregistry https://my-registry.example.com --namespace myteam

# Set as default
ramble registry default myregistry
```

## Environment Variables

The CLI respects standard Nomad environment variables:

| Variable | Description |
|----------|-------------|
| `NOMAD_ADDR` | Nomad server address (default: `http://127.0.0.1:4646`) |
| `NOMAD_TOKEN` | Nomad ACL token |
| `NOMAD_CACERT` | Path to CA certificate |
| `NOMAD_CLIENT_CERT` | Path to client certificate |
| `NOMAD_CLIENT_KEY` | Path to client key |
| `RAMBLE_TOKEN` | Ramble API token; overrides the token stored by `ramble login` for the default registry only (see [Authentication](/docs/cli/auth)) |
| `RAMBLE_NO_UPDATE_CHECK` | Set to any value to turn off the update check (see below) |

## Update Check

Once a day at most, the CLI asks the GitHub Releases API for the latest Ramble release and prints a notice on stderr if it is newer than the installed version. The request carries no identifier, and the result is cached in your user cache directory (`ramble/update-check.json`). Homebrew installs are told to run `brew upgrade ramble`; other installs get the download link.

The check is skipped for `ramble server`, for development builds, when `RAMBLE_NO_UPDATE_CHECK` is set, and when `CI` is set.

## Global Flags

| Flag | Description |
|------|-------------|
| `--registry, -r` | Registry to use (overrides default) |
| `--help, -h` | Show help for any command |

## Command Categories

- [Pack Commands](/docs/cli/pack) - Discover, render, and run packs
- [Job Commands](/docs/cli/job) - Run and validate job files
- [Registry Commands](/docs/cli/registry) - Manage registries
- [Authentication Commands](/docs/cli/auth) - Log in and out of a registry
- [Publish and Delete](/docs/cli/publish) - Publish packs and jobs, delete them
- [Cache Commands](/docs/cli/cache) - Manage local cache
