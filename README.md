# Tallyfy CLI

Deterministic, scriptable Tallyfy workflow automation for your terminal.

[![ci](https://github.com/tallyfy/cli/actions/workflows/ci.yml/badge.svg)](https://github.com/tallyfy/cli/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/tallyfy/cli?sort=semver)](https://github.com/tallyfy/cli/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/tallyfy/cli.svg)](https://pkg.go.dev/github.com/tallyfy/cli)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)

`tallyfy` is the official command-line interface for [Tallyfy](https://tallyfy.com). It launches processes, completes tasks, exports and imports blueprints, and gates CI/CD pipelines on human approvals. One static binary, real exit codes, no browser and no AI client in the loop.

Tallyfy already has a web UI (for people), a REST API (for embedding), and an [MCP server](https://tallyfy.com/products/pro/integrations/mcp-server/) (for AI assistants). The CLI is the fourth surface: the one built for repeatable, headless automation. Same engine underneath, a different job.

> **Vocabulary.** Tallyfy's app says *template* and *process*; the API says *checklist* and *run*. This CLI's commands are `blueprint` and `process`, with `checklist` and `runs` as aliases (`tallyfy checklist list` works too).

## Install

### Homebrew (macOS and Linux)

```sh
brew install tallyfy/tap/tallyfy
```

### Direct download

Grab a binary from [Releases](https://github.com/tallyfy/cli/releases), verify the checksum, and put it on your `PATH`:

```sh
VERSION=0.1.6
curl -fsSLO "https://github.com/tallyfy/cli/releases/download/v${VERSION}/tallyfy_${VERSION}_darwin_arm64.tar.gz"
curl -fsSLO "https://github.com/tallyfy/cli/releases/download/v${VERSION}/checksums.txt"
shasum -a 256 --check --ignore-missing checksums.txt
tar -xzf "tallyfy_${VERSION}_darwin_arm64.tar.gz" tallyfy
sudo mv tallyfy /usr/local/bin/
```

### Go install

```sh
go install github.com/tallyfy/cli/cmd/tallyfy@latest
```

### Windows

Download the `windows` zip from [Releases](https://github.com/tallyfy/cli/releases), unzip it, then unblock the binary:

```powershell
Unblock-File .\tallyfy.exe
```

Binaries are not yet code-signed or notarized. See [docs/install.md](docs/install.md) for the Gatekeeper and SmartScreen details.

## Quick start

```sh
# 1. Sign in: opens your browser to the token page, then paste the token.
tallyfy login

# 2. Pick an organization (multi-org accounts).
tallyfy org list
tallyfy org use org_abc123

# 3. Read.
tallyfy blueprint list
tallyfy blueprint get bp_123 --output json | jq '.title'

# 4. Act. --blueprint takes the blueprint's ID.
tallyfy process launch --blueprint bp_123 --name "Jo Smith"
tallyfy task list --process run_456 --open
```

Name a blueprint by its ID, not by its title. `tallyfy blueprint list` shows each blueprint's ID in the first column, and it is also in the address of the blueprint's page in Tallyfy.

## What the CLI is for

- **Workflows as code.** Export a blueprint to JSON, commit it, review changes in a pull request, and promote the same definition from a sandbox org to production. The import brings the steps, milestones, form fields and the blueprint's own kick-off form across, and points the variables in your texts at the new fields. When the original was published, the import publishes the new blueprint too, and it exits with code 9 when it cannot. Before it creates anything, it looks in the org for the blueprints that a step launches, and for the lists and list columns that a field uses. When the org lacks one of them, the import stops with exit code 7. Only an administrator sees every list, so anybody else gets a warning about a list that they cannot see. The import leaves off an assignee, a guest, a default tag or the member who shares the public kick-off form when the org would refuse them, and a warning names each one. Another org does not get the default folder for the processes, or a kick-off form that the blueprint borrows from another one, because both belong to the org the file came from. The setting that asks for a tag or a folder at every launch goes together with the default one. Another warning is about what the file does not hold, such as job titles and tags. Automations are not copied yet. `tallyfy blueprint import --help` says more about each of these. An export says so when the file holds guests' email addresses or webhook addresses, because those should not go into a public repository.
  ```sh
  tallyfy blueprint export bp_123 --org org_sandbox > blueprints/onboarding.json
  tallyfy blueprint import blueprints/onboarding.json --org org_prod --dry-run
  tallyfy blueprint import blueprints/onboarding.json --org org_prod
  ```
- **Bulk operations.** Launch one process per CSV row, with a dry run first and a clean exit code when some rows fail.
  ```sh
  tallyfy process launch --blueprint bp_123 --from-csv new-hires.csv --dry-run
  ```
- **CI/CD approval gates.** Block a deploy until a human approves a task.
  ```sh
  tallyfy task wait --process "$RUN_ID" --task "VP sign-off" --timeout 2h || exit 1
  ```
  If the task is an approval task, the command exits 0 when it is approved. It exits 10 when it ended without an approval, and stderr says whether it was rejected or has no stored answer. If the task is not completed before the timeout, the command exits 1. For any other task it exits 0 once the task is completed. With a title, `--task` takes the first task in the process's list that has that title, so pass the task ID when a title can repeat.
  To answer an approval task from the command line, use `tallyfy task complete <taskID> --process "$RUN_ID" --approve` or `--reject`. For any other task these flags are refused.
- **Multi-org management.** Run one script across every organization you belong to. In each org, assignees, guests, a default tag and a default folder that org would refuse are left off, with a warning.
  ```sh
  for org in $(tallyfy org list --all --output ndjson | jq -r '.id'); do
    tallyfy blueprint import standard-sop.json --org "$org"
  done
  ```

## Using it in CI

Set a token as an environment variable and run headless. The CLI never prompts when there is no TTY.

```sh
export TALLYFY_API_TOKEN="$TALLYFY_TOKEN"   # a secret in your CI settings
tallyfy process launch --blueprint bp_123 --name "Release $GIT_TAG" --no-input --yes
```

Prefer an **application token** over a personal token for CI. Personal tokens are invalidated when you log out of the Tallyfy web app.

### JSON output

`-o json` prints a list as an array, also when it has one row or none. `tallyfy blueprint get`, `process get`, `task get` and `guest get` print one object. A control character in a value is a JSON escape there, such as `\u001b`.

### Exit codes

Every command returns a stable exit code, so pipelines can branch on the outcome:

| Code | Meaning |
|------|---------|
| 0 | Success |
| 1 | Generic error |
| 2 | Usage or bad flags, or a project value that waits for `tallyfy trust` |
| 3 | Authentication error |
| 4 | Blocked by a permission rule, by a limit in the managed settings that cannot be read, or because a `tallyfy api` request names an organization other than the managed `auth.forceOrg` or cannot be read in full |
| 5 | Not found |
| 6 | Rate-limited after retries |
| 7 | Validation error, or an import that needs a blueprint or a list the organization does not have |
| 8 | Blocked by a hook |
| 9 | Partial failure in a bulk operation, or an import that made the blueprint and could not publish it |
| 10 | The approval task that `task wait` waited for ended without an approval |

## Configuration and safety

Settings live in layered JSON files with strict precedence (managed policy > flags > local > project > user > built-in defaults). Scalar keys override by precedence; permission rules, hooks, and MCP server lists merge across scopes.

A project's `.tallyfy/` folder can come from someone else. Until you run `tallyfy trust` in that project, only the few settings that make the CLI stricter apply, such as deny rules. Every other setting is skipped with a warning, and a skipped hook does not stop the command. When the project names a `baseUrl`, an `org` or an `auth.apiKeyHelper` other than yours, a command that needs it stops with exit code 2 and says how to go on. [SECURITY.md](SECURITY.md) has the whole list, and what to do in CI.

```jsonc
// ~/.tallyfy/settings.json
{
  "$schema": "https://cli.tallyfy.com/schemas/settings.json",
  "org": "org_abc123",
  "output": "table",
  "permissions": {
    "defaultMode": "ask",
    "allow": ["Blueprint(list)", "Process(list)", "Task(list)"],
    "deny":  ["Blueprint(delete)", "*(delete)"]
  }
}
```

Permission rules have the form `Resource(verb)`. They cover the commands that work with your Tallyfy data: `blueprint`, `process`, `task`, `user`, `guest`, `group`, `folder`, `tag`, `org list`, `org use`, `whoami` and `api`. They do not cover the commands that set up the CLI itself, such as `login`, `config`, `mcp`, `trust` and `update`. Deny always wins.

An organization can set rules for everyone who uses a computer, in its managed settings. Nothing loosens what they set:

- A deny rule there blocks, and an ask rule there asks, also when your own settings allow the command. Only an allow rule in the managed settings answers a managed ask rule.
- With `permissions.allowManagedRulesOnly`, only the allow rules there count. A command that none of them matches is refused. That includes commands that only read, and commands that an ask rule there names.
- If a limit there cannot be read, such as a deny rule or the whole file, the commands that rules cover stop with exit code 4. The message names the file. `tallyfy doctor`, `config` and `update` still run. A key in `permissions` or `auth` there that this version does not know gets a warning.
- `auth.forceOrg` is the one organization that commands can act in. For `tallyfy api` it covers the path of the request, and the fields `tenant`, `org` and `organization_id` at every level of its query and of its JSON body. A request that names another organization is refused with exit code 4.
- `auth.apiKeyHelper` supplies the API token, and `update.channel` is the channel that `tallyfy update` uses. An install that Homebrew manages always uses the stable channel. `telemetry.enabled` and `update.autoUpdate` turn usage telemetry and the daily check for a new version on or off.

Answering an approval task has its own verbs, `Task(approve)` and `Task(reject)`. A deny rule, an ask rule or a hook matcher for `Task(complete)` applies to both of them too, and an allow rule for `Task(complete)` does not.

A hook gets a JSON event on its standard input. When it runs for `task complete`, `args` in that event can hold:

| Name | Value | Hooks |
|------|-------|-------|
| `caller_answer` | `approved` or `rejected`, the answer you gave with `--approve` or `--reject` | `PreComplete`, `PostComplete` |
| `task_complete` | `true` or `false`. It is `false` while other people still have to complete the task | `PostComplete` |
| `is_approved` | `true` or `false`, the answer of the whole task. It is there only once the task has one | `PostComplete` |

Every command that deletes runs the `PreDelete` and `PostDelete` hooks. A hook matcher, a deny rule or an ask rule `*(delete)` covers all of them. Two of these commands also have a name of their own in rules and matchers:

| Command | Rule or matcher | Resource in the event |
|---------|-----------------|-----------------------|
| `tallyfy blueprint automation delete` | `Blueprint(automation)` | `automation` |
| a delete that you send with `tallyfy api` | `Api(request)` | `api`, and the ID is the method and the path |

With a managed `auth.forceOrg`, a deny rule, an ask rule or a delete hook, `tallyfy api` has to read the whole request first. It refuses one whose query or body it cannot read in full, such as a body that is not JSON, with exit code 4.

On Windows, a hook that names a program or a script without a path gets it from your `PATH`, and not from the current folder. For one in the current folder, write `.\name` or its full path. The same goes for `auth.apiKeyHelper`.

When you are stuck:

```sh
tallyfy doctor                       # validate config, auth, connectivity, rules
tallyfy config list --show-sources   # see which file supplied each setting
```

Credentials are stored in your OS keychain (macOS Keychain, Windows Credential Manager, libsecret on Linux), with an encrypted-file fallback for headless machines. Tokens never land in a settings file.

## Documentation

- Product docs: <https://tallyfy.com/products/pro/integrations/cli/>
- Which surface to use (CLI vs API vs MCP): <https://tallyfy.com/products/pro/integrations/cli/cli-vs-api-vs-mcp/>
- REST API: <https://tallyfy.com/products/pro/integrations/open-api/>
- Per-command help: `tallyfy <command> --help`

## Versioning and support

`tallyfy` follows [Semantic Versioning](https://semver.org). Check for and install updates with:

```sh
tallyfy update --check
tallyfy update
```

At a terminal, the CLI looks for a newer version once a day and says so when there is one. For that it asks GitHub for the newest release, without a token, and sends nothing about you or your data. Set `update.autoUpdate` to `false` to turn it off. `tallyfy update --dry-run` names the newest version on your channel, and installs nothing. An install that Homebrew manages is sent to `brew upgrade`, in the daily message too, and also with `--check` and `--dry-run`. There the CLI looks at the stable channel, whatever `update.channel` says, because Homebrew gets no prerelease.

(If you installed via Homebrew, use `brew upgrade tallyfy/tap/tallyfy` instead.)

## Contributing

Issues and pull requests are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) for the development setup and conventions, and [SECURITY.md](SECURITY.md) for reporting vulnerabilities.

## License

[Apache-2.0](LICENSE). Copyright Tallyfy, Inc.
