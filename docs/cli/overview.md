# CLI Overview

The Ramble CLI lets you discover, render and run packs and jobs on Wander or HashiCorp Nomad clusters from the command line.

It submits with `wander` when it is installed, otherwise with `nomad`. The address comes from `--addr`, or from `WANDER_ADDR` or `NOMAD_ADDR`.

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

Jobs are submitted through the `wander` or `nomad` CLI, which reads these variables. Wander also accepts `WANDER_` versions, such as `WANDER_ADDR` and `WANDER_TOKEN`, and uses them first.

| Variable | Description |
|----------|-------------|
| `NOMAD_ADDR` | Cluster address (default: `http://127.0.0.1:4646`); `--addr` overrides it |
| `NOMAD_TOKEN` | ACL token |
| `NOMAD_CACERT` | Path to CA certificate |
| `NOMAD_CLIENT_CERT` | Path to client certificate |
| `NOMAD_CLIENT_KEY` | Path to client key |
| `RAMBLE_TOKEN` | Ramble API token; overrides the token stored by `ramble login` for the default registry only (see [Authentication](/docs/cli/auth)) |
| `RAMBLE_NO_UPDATE_CHECK` | Set to any value to turn off the update check (see below) |
| `RAMBLE_NO_USAGE_ID` | Set to any value to leave the installation ID out of the update check (see below) |

## Update Check

Once per UTC day at most, the CLI sends a check to `https://updates.openwander.org/v1/ramble/check`. The request is a JSON body with these fields and nothing else:

| Field | Value |
|-------|-------|
| `version` | The installed Ramble version, for example `0.6.2` |
| `os` | `linux`, `darwin`, `windows`, `freebsd` or `other` |
| `arch` | `amd64`, `arm64`, `arm` or `other` |
| `role` | `cli` |
| `instance_id` | A random 32-character ID, left out when `RAMBLE_NO_USAGE_ID` is set |

The installation ID is generated on the first check and stored in `~/.config/ramble/instance-id` (or `$XDG_CONFIG_HOME/ramble/instance-id`). It is random and is not derived from the machine or the user. The update service uses it to count installations.

The reply lists the latest release and the published security advisories. It is cached in your user cache directory (`ramble/update-check.json`). Deleting the cache does not change the installation ID.

The CLI prints on stderr:

- a notice when a newer release exists;
- a warning for each security advisory that affects the installed CLI, after every command, until you upgrade.

Homebrew installs are told to run `brew upgrade ramble`; other installs get the download link. A failed check prints nothing and does not affect the command.

The check is skipped for `ramble server`, `ramble version` and development builds. `RAMBLE_NO_UPDATE_CHECK` or `CI` set to any value turns the check off completely. `RAMBLE_NO_USAGE_ID` keeps the check and the notices but leaves the installation ID out, so the check is not counted.

What the update service keeps, and for how long: [openwander.org/privacy](https://openwander.org/privacy).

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
- [Publish, Edit and Delete](/docs/cli/publish) - Publish packs and jobs, change their details, delete them
- [Cache Commands](/docs/cli/cache) - Manage local cache
