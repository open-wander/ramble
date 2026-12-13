# Ramble Documentation

Ramble is a registry for [Wander](https://openwander.org/wander/) and HashiCorp Nomad job files and packs, with a CLI for discovering, rendering, running and publishing them. Wander is a drop-in replacement for Nomad 1.6.5 and runs the same job files and packs.

## Quick Links

- [Getting Started](/docs/getting-started) - Installation and first steps
- [Web Interface](/docs/web-interface) - Using the registry website
- [CLI Overview](/docs/cli/overview) - Command-line tool usage
- [API Reference](/docs/api) - REST API documentation

## Features

### Registry Server
- **Modern UI** - Responsive design with live search
- **Job & Pack Registry** - Discover and share job files and packs for Wander and Nomad
- **Versioning** - Git tag-based version management
- **Webhooks** - Automatic updates on new releases
- **Organizations** - Team collaboration features

### CLI Tool
- **Pack Discovery** - Search and browse packs from registries
- **Template Rendering** - Render pack templates with variables
- **Direct Submission** - Run packs and jobs on Wander or Nomad clusters
- **Multi-Registry** - Manage multiple registries
- **Caching** - Local pack caching for offline use

## CLI Commands

```
ramble
├── server              # Start the web server
├── pack
│   ├── list            # List packs from registry
│   ├── info <pack>     # Get pack details
│   ├── run <pack>      # Download, render, and submit to the cluster
│   └── render <pack>   # Render templates without submitting
├── job
│   ├── list            # List jobs from registry
│   ├── info <job>      # Get job details
│   ├── run <file>      # Submit a raw .nomad.hcl file
│   └── validate <file> # Validate a job file
├── registry
│   ├── list            # List configured registries
│   ├── add <name>      # Add a new registry
│   ├── remove <name>   # Remove a registry
│   └── default <name>  # Set default registry
├── cache
│   ├── list            # Show cached packs
│   ├── clear           # Clear cache
│   └── path            # Show cache directory
└── version             # Show version information
```
