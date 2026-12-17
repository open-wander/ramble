# Publish, Edit and Delete

Publish packs and jobs to a registry from the command line, change their details, and delete them again. These commands call the authenticated `/v1` API, so they need an API token: run `ramble login` (see [Authentication](/docs/cli/auth)) or set `RAMBLE_TOKEN`. They need a token with **write** scope. Tokens are only ever sent over https, or plain http to `localhost`, and are never sent to a different host after a redirect.

The `pack` and `job` commands are identical apart from the resource type.

## publish

```bash
ramble pack publish --repo https://github.com/alice/packs --path packs/mysql --version v1.0.0
ramble job publish  --repo https://github.com/alice/jobs  --path web.nomad.hcl --version v2.1.0
```

| Flag | Description |
|------|-------------|
| `--repo` | Git repository URL (required) |
| `--version` | Version to publish, for example `v1.0.0` (required) |
| `--path` | Path of the pack or job inside the repository (default: the repository root) |
| `--namespace` | Namespace to publish under (default: see below) |
| `--name` | Name (default: see below) |
| `--registry, -r` | Registry name (default: the default registry) |

The command looks up `NAMESPACE/NAME` first:

- **Not found:** the resource is created with its first version. The command prints its webhook URL and its webhook secret.
- **Found:** the version is queued, and the registry fetches it in the background. If the existing resource is a job and you ran `ramble pack publish` (or the reverse), the command fails and tells you which command to use.
- **Version already exists:** the registry's message is printed and the command exits non-zero.

### Defaults

`--name` defaults to the last element of `--path`, without a `.nomad.hcl`, `.nomad` or `.hcl` extension (so `web.nomad.hcl` publishes as `web`). With no `--path`, or `--path .`, it is the last element of the repository URL with any `.git` suffix removed. Names and namespaces may contain letters, digits, `.`, `_` and `-`; pass `--name` when the default does not fit.

`--namespace` defaults to the token's organisation when the token is restricted to one, and to the username of the token owner otherwise. The command prints `Using namespace X` on stderr when it applies the default. Pass `--namespace` to publish under an organisation you belong to with a personal token.

### Licence and description

`publish` sends no licence or description. The registry takes the licence ID GitHub reports for the repository (for example `MPL-2.0`); for other hosts it recognises common licences in the `LICENSE` file and otherwise uses the file's first line. The description is filled from the pack's `metadata.hcl` or from the repository's description when the version is fetched. Change either with `edit`.

### The webhook secret

The webhook secret is returned by the registry only when the resource is created. The command prints it once, followed by a note, and it cannot be shown again. Store it, then configure it in your Git host's webhook. If you lose it, rotate it in the web interface.

## edit

```bash
ramble pack edit alice/mysql --tags database,sql
ramble job edit alice/web --description "Web frontend" --license MPL-2.0
ramble job edit alice/web --tags ""
```

| Flag | Description |
|------|-------------|
| `--description` | New description; `""` clears it |
| `--license` | New licence, for example `MPL-2.0`; `""` sets it to `Unknown` |
| `--tags` | Comma-separated tags; replaces all tags, `""` removes them |
| `--repo` | New Git repository URL |
| `--path` | New path inside the repository; `""` clears it |
| `--registry, -r` | Registry name (default: the default registry) |

Only the flags you pass are changed; pass at least one. Tags are trimmed and lowercased, and must be 2-20 characters of `a-z`, `0-9` and `-`, at most 10. The registry names any tag it rejects. The name, type and namespace cannot be changed. The command checks that the resource's type matches the command and prints the result. `ramble pack info` and `ramble job info` show the current values.

## delete

```bash
ramble pack delete alice/mysql
ramble job delete alice/web --yes
```

| Flag | Description |
|------|-------------|
| `--yes, -y` | Do not ask for confirmation |
| `--registry, -r` | Registry name (default: the default registry) |

The argument must be `NAMESPACE/NAME`. The command looks the resource up, checks that its type matches the command, and asks `Delete pack NAMESPACE/NAME? [y/N]`. Only `y` or `yes` proceeds. Deleting removes the resource and all its versions.

When stdin is not a terminal the command refuses to run without `--yes`, even if an answer is piped in.

## Use in CI

Create a token with write scope at `<registry>/settings/tokens` (restrict it to an organisation where possible) and store it as a CI secret named `RAMBLE_TOKEN`. `RAMBLE_TOKEN` applies to the default registry only and is ignored for any other registry selected with `--registry`. Make the target registry the default (`ramble registry default <name>`) or use the built-in default.

```bash
export RAMBLE_TOKEN="$RAMBLE_API_TOKEN"   # from your CI secret store
ramble pack publish \
  --repo "https://github.com/$GITHUB_REPOSITORY" \
  --path packs/mysql \
  --version "$GIT_TAG"
```

Warning: when the resource does not exist yet, the first publish prints the webhook secret, and CI logs are often readable by many people. Create the resource once from your own terminal, or rotate the webhook secret after the first CI run.

## Errors

The registry's error message is printed with its HTTP status, for example `server error (409): version v1.0.0 already exists`. A 401 suggests `ramble login`, and a 429 means the registry is rate limiting you: try again later.
