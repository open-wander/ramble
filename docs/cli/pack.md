# Pack Commands

Commands for discovering, rendering and running packs on Wander or Nomad clusters.

## pack list

List packs from a registry.

```bash
# List all packs
ramble pack list

# List from specific namespace
ramble pack list --namespace myuser

# Search packs
ramble pack list --search mysql

# Use a different registry
ramble pack list --registry myregistry
```

**Flags:**

| Flag | Short | Description |
|------|-------|-------------|
| `--namespace` | `-n` | Filter by namespace |
| `--search` | `-s` | Search query |
| `--registry` | `-r` | Registry to use |

## pack info

Get detailed information about a pack.

```bash
ramble pack info myuser/mysql

# Show specific version
ramble pack info myuser/mysql@v1.2.0
```

**Output includes:**
- Name, namespace and ID
- Description, licence, repository URL, file path and tags
- Available versions

`--json` prints the same fields as JSON. Change them with `ramble pack edit` (see [Publish, Edit and Delete](/docs/cli/publish)).

## pack render

Render pack templates without submitting them.

```bash
# Render with variables
ramble pack render myuser/mysql --var db_name=mydb --var port=3306

# Render specific version
ramble pack render myuser/mysql@v1.2.0 --var db_name=mydb

# Variables from file
ramble pack render myuser/mysql --var-file vars.json

# Output to file
ramble pack render myuser/mysql --var db_name=mydb --output job.nomad.hcl
```

**Flags:**

| Flag | Short | Description |
|------|-------|-------------|
| `--var` | `-v` | Set variable (repeatable) |
| `--var-file` | | Load variables from an HCL or JSON file |
| `--output` | `-o` | Write output to file |
| `--registry` | `-r` | Registry to use |

## pack run

Download, render and submit a pack. The CLI submits with `wander` when it is installed, otherwise with `nomad`. The address comes from `--addr`, or from `WANDER_ADDR` or `NOMAD_ADDR`.

```bash
# Run a pack
ramble pack run myuser/mysql --var db_name=mydb

# Dry run (render only, don't submit)
ramble pack run myuser/mysql --var db_name=mydb --dry-run

# Run specific version
ramble pack run myuser/mysql@v1.2.0 --var db_name=mydb

# Variables from file
ramble pack run myuser/mysql --var-file vars.json

# Submit to a specific cluster
ramble pack run myuser/mysql --addr http://localhost:4646
```

**Flags:**

| Flag | Short | Description |
|------|-------|-------------|
| `--var` | `-v` | Set variable (repeatable) |
| `--var-file` | | Load variables from an HCL or JSON file |
| `--dry-run` | | Render only, don't submit |
| `--output` | `-o` | Write the rendered job to a file instead of submitting |
| `--registry` | `-r` | Registry to use |
| `--addr` | | Cluster address; overrides `WANDER_ADDR` and `NOMAD_ADDR` (`--nomad-addr` still works) |

## Variable Files

`--var-file` reads the same HCL var files as `nomad-pack -f`, so the example files that ship with a pack work unchanged:

```hcl
db_name     = "mydb"
port        = 3306
datacenters = ["dc1", "dc2"]
resources = {
  cpu    = 500
  memory = 256
}
```

JSON works too:

```json
{
  "db_name": "mydb",
  "port": 3306,
  "datacenters": ["dc1", "dc2"],
  "resources": {"cpu": 500, "memory": 256}
}
```

A `.hcl` file is read as HCL and a `.json` file as JSON; any other file is tried as JSON, then HCL. Values must be literals: references to variables and function calls are rejected. A name may carry the pack's own name as a prefix (`mysql.db_name = "mydb"`), the format of older nomad-pack var files. Ramble has no dependency packs, so any other prefix is an error. `--var` overrides the file, and the file overrides the pack's defaults.

## Template Functions

Pack templates use `[[ ]]` delimiters. All [sprig](https://masterminds.github.io/sprig/) functions are available, as in nomad-pack, so a pack that renders with `nomad-pack render` also renders with ramble. `fail` stops the render with its message, which packs use to validate variables. Ramble adds or replaces these functions:

| Function | Description | Example |
|----------|-------------|---------|
| `var "name" .` | Get variable value | `[[ var "db_name" . ]]` |
| `meta "key" .` | Get pack metadata | `[[ meta "pack.name" . ]]` |
| `quote` | Wrap in quotes | `[[ var "name" . \| quote ]]` |
| `toStringList` | Convert to HCL list | `[[ var "dcs" . \| toStringList ]]` |
| `coalesce` | First non-empty value | `[[ coalesce (var "name" .) "default" ]]` |
| `toJSON` | Convert to JSON | `[[ var "config" . \| toJSON ]]` |
| `indent N` | Indent by N spaces, leaving blank lines empty | `[[ var "block" . \| indent 2 ]]` |
| `nindent N` | Newline, then `indent N` | `[[ var "block" . \| nindent 4 ]]` |

## publish, edit and delete

`ramble pack publish` registers a pack from a Git repository or adds a new version, `ramble pack edit NAMESPACE/NAME` changes its description, licence, tags, repository URL or file path, and `ramble pack delete NAMESPACE/NAME` removes it. All three need an API token (see [Authentication](/docs/cli/auth)). Details, flags and CI usage are in [Publish, Edit and Delete](/docs/cli/publish).

```bash
ramble pack publish --repo https://github.com/alice/repo --version v1.0.0
ramble pack edit alice/name --tags database,sql
ramble pack delete alice/name
```
