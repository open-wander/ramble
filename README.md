# Ramble - Job & Pack Registry for Wander and Nomad

[![CI](https://github.com/open-wander/ramble/actions/workflows/ci.yml/badge.svg)](https://github.com/open-wander/ramble/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/open-wander/ramble)](https://github.com/open-wander/ramble/releases/latest)
[![Go Version](https://img.shields.io/github/go-mod/go-version/open-wander/ramble)](https://go.dev/)
[![License](https://img.shields.io/github/license/open-wander/ramble)](LICENSE)
[![Docker](https://img.shields.io/badge/docker-ghcr.io-blue)](https://github.com/open-wander/ramble/pkgs/container/ramble)

A registry for [Wander](https://openwander.org/wander/) and HashiCorp Nomad job files and packs, with a CLI for discovering, rendering, running and publishing them. The public registry is https://ramble.openwander.org.

Wander is an open-source workload orchestrator and a drop-in replacement for HashiCorp Nomad 1.6.5. It runs the same job files and packs. The CLI submits jobs with `wander` when it is installed, otherwise with `nomad`.

## Features

### Registry Server
- **Modern UI:** Responsive design using Tailwind CSS
- **Interactive Search:** Live search-as-you-type powered by HTMX
- **Job/Pack Registry:** Discover and share job files and packs for Wander and Nomad
- **Authentication:** User accounts and OAuth sign-in (GitHub, GitLab)
- **API:** `/v1` JSON API with scoped API tokens
- **Organizations:** Team collaboration features
- **Webhooks:** Automatic version updates on git tag push

### CLI Tool
- **Pack Discovery:** Search and browse packs from registries
- **Template Rendering:** Render pack templates with variables
- **Direct Submission:** Run packs and jobs on Wander or Nomad clusters
- **Publishing:** Publish and delete pack and job versions with an API token
- **Multi-Registry:** Manage multiple registries
- **Caching:** Local pack caching for offline use

## Tech Stack

- **Backend:** Go 1.27+, Fiber v2
- **Database:** PostgreSQL (GORM)
- **Frontend:** HTMX, Hyperscript, Tailwind CSS
- **CLI:** Cobra

## Installation

### Homebrew (macOS & Linux)

```bash
brew install --cask open-wander/tap/ramble
```

### Download Binary

```bash
# macOS (Apple Silicon)
curl -L https://github.com/open-wander/ramble/releases/latest/download/ramble_Darwin_arm64.tar.gz | tar xz
sudo mv ramble /usr/local/bin/

# macOS (Intel)
curl -L https://github.com/open-wander/ramble/releases/latest/download/ramble_Darwin_x86_64.tar.gz | tar xz
sudo mv ramble /usr/local/bin/

# Linux (x86_64)
curl -L https://github.com/open-wander/ramble/releases/latest/download/ramble_Linux_x86_64.tar.gz | tar xz
sudo mv ramble /usr/local/bin/

# Linux (ARM64)
curl -L https://github.com/open-wander/ramble/releases/latest/download/ramble_Linux_arm64.tar.gz | tar xz
sudo mv ramble /usr/local/bin/

# Windows (x86_64) - download and extract the zip
# https://github.com/open-wander/ramble/releases/latest/download/ramble_Windows_x86_64.zip
```

### Security Notes

**macOS**: The binaries are signed and notarised by Apple.

**Windows**: The binary is not code-signed. If SmartScreen shows "Windows protected your PC", click "More info" then "Run anyway".

### Using Docker

```bash
docker pull ghcr.io/open-wander/ramble:latest
```

## CLI Quick Start

```bash
# List packs from the default registry
ramble pack list

# Get pack information
ramble pack info myuser/mysql

# Run a pack (renders and submits with wander, or nomad if wander is not installed)
ramble pack run myuser/mysql --var db_name=mydb

# Submit to a specific cluster
ramble pack run myuser/mysql --addr http://localhost:4646

# Dry run (render only)
ramble pack run myuser/mysql --var db_name=mydb --dry-run

# Run a local job file
ramble job run myjob.nomad.hcl
```

### CLI Commands

```
ramble
├── server              # Start the web server
├── migrate             # Database migration utilities
├── login / logout      # Store or remove the API token for a registry
├── pack
│   ├── list            # List packs from registry
│   ├── info <pack>     # Get pack details
│   ├── run <pack>      # Download, render, and submit to the cluster
│   ├── render <pack>   # Render templates without submitting
│   ├── publish         # Publish a pack version
│   └── delete <pack>   # Delete a pack
├── job
│   ├── list            # List jobs from registry
│   ├── info <job>      # Get job details
│   ├── run <file>      # Submit a job file or registry job
│   ├── validate <file> # Validate a job file
│   ├── publish         # Publish a job version
│   └── delete <job>    # Delete a job
├── registry
│   ├── list            # List configured registries
│   ├── add <name>      # Add a new registry
│   ├── remove <name>   # Remove a registry
│   ├── default <name>  # Set default registry
│   └── browse          # Browse namespaces on a registry
├── cache
│   ├── list            # Show cached packs
│   ├── clear           # Clear cache
│   └── path            # Show cache directory
└── version             # Show version information
```

## Server Quick Start

### Prerequisites

- Go 1.27+
- PostgreSQL

### Local Development

1. **Clone the repository:**
   ```bash
   git clone https://github.com/open-wander/ramble.git
   cd ramble
   make bootstrap
   ```
   `make bootstrap` installs the dev tools and enables the repo git hooks. Pull requests
   must pass the [DCO](https://developercertificate.org/) check, so every commit needs a
   `Signed-off-by` trailer; the hook adds it for you (the same as `git commit -s`).

2. **Set up the database:**
   ```bash
   export DATABASE_URL="host=localhost user=postgres password=postgres dbname=rmbl port=5432 sslmode=disable"
   ```

3. **Run the server:**
   ```bash
   make run
   # or
   ramble server
   ```
   The server starts on `http://localhost:3000`.

### Using Docker

```bash
docker run -p 3000:3000 \
  -e DATABASE_URL="your-connection-string" \
  -e SESSION_SECRET="your-secret" \
  ghcr.io/open-wander/ramble:latest
```

## Documentation

Documentation:
- [Getting Started](docs/getting-started.md)
- [Web Interface](docs/web-interface.md)
- [CLI Commands](docs/cli/overview.md)
- [Authentication](docs/cli/auth.md)
- [Publishing](docs/cli/publish.md)
- [API Reference](docs/api.md)

## Deployment

Self-hosting a registry: [Self-Hosting Guide](SELF-HOSTING.md).

The public registry at ramble.openwander.org is released with
`gh workflow run release.yml -f bump_type=patch`. The workflow tags the release,
builds the multi-arch image, pushes `ghcr.io/open-wander/ramble:<version>`, scans
it and runs `deploy/nomad/ramble.nomad.hcl` with the image as a variable. Nothing
is edited on any server. Details: [docs/deployment.md](docs/deployment.md) and
[deploy/nomad/README.md](deploy/nomad/README.md).

## License

[MPL-2.0](LICENSE)
