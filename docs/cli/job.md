# Job Commands

Commands for listing, running and validating Wander and Nomad job files.

The CLI submits with `wander` when it is installed, otherwise with `nomad`. The address comes from `--addr`, or from `WANDER_ADDR` or `NOMAD_ADDR`.

## job list

List jobs from a registry.

```bash
# List all jobs
ramble job list

# List from specific namespace
ramble job list --namespace myuser

# Search jobs
ramble job list --search postgres

# Use a different registry
ramble job list --registry myregistry
```

**Flags:**

| Flag | Short | Description |
|------|-------|-------------|
| `--namespace` | `-n` | Filter by namespace |
| `--search` | `-s` | Search query |
| `--registry` | `-r` | Registry to use |

## job info

Get detailed information about a job.

```bash
ramble job info myuser/postgres

# Show specific version
ramble job info myuser/postgres@v1.0.0
```

**Output includes:**
- Name, namespace and ID
- Description, licence, repository URL, file path and tags
- Available versions

`--json` prints the same fields as JSON. Change them with `ramble job edit` (see [Publish, Edit and Delete](/docs/cli/publish)).

## job run

Submit a job file to a Wander or Nomad cluster.

```bash
# Run a local job file
ramble job run myjob.nomad.hcl

# Run from registry
ramble job run myuser/postgres

# Run specific version
ramble job run myuser/postgres@v1.0.0

# Print the job without submitting it
ramble job run myjob.nomad.hcl --dry-run

# Submit to a specific cluster
ramble job run myjob.nomad.hcl --addr http://localhost:4646
```

**Flags:**

| Flag | Short | Description |
|------|-------|-------------|
| `--dry-run` | | Print the job without submitting it |
| `--registry` | `-r` | Registry to use (for registry jobs) |
| `--addr` | | Cluster address; overrides `WANDER_ADDR` and `NOMAD_ADDR` (`--nomad-addr` still works) |

## job validate

Validate a local job file without submitting it.

```bash
ramble job validate myjob.nomad.hcl
```

This command runs `wander job validate`, or `nomad job validate` when Wander is not installed. `--addr` sets the cluster address.

## Job File Format

Ramble works with standard job files, which run on Wander and on Nomad:

```hcl
job "example" {
  datacenters = ["dc1"]
  type = "service"

  group "web" {
    count = 3

    task "server" {
      driver = "docker"

      config {
        image = "nginx:latest"
        ports = ["http"]
      }

      resources {
        cpu    = 100
        memory = 128
      }
    }

    network {
      port "http" {
        to = 80
      }
    }
  }
}
```

Jobs can use `.nomad` or `.nomad.hcl` file extensions.

## publish, edit and delete

`ramble job publish` registers a job from a Git repository or adds a new version, `ramble job edit NAMESPACE/NAME` changes its description, licence, tags, repository URL or file path, and `ramble job delete NAMESPACE/NAME` removes it. All three need an API token (see [Authentication](/docs/cli/auth)). Details, flags and CI usage are in [Publish, Edit and Delete](/docs/cli/publish).

```bash
ramble job publish --repo https://github.com/alice/repo --version v1.0.0
ramble job edit alice/name --tags database,sql
ramble job delete alice/name
```
