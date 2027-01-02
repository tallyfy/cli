# Security Policy

## Reporting a vulnerability

Please do not open a public GitHub issue for security vulnerabilities.

Report suspected vulnerabilities privately to **security@tallyfy.com**. Include:

- a description of the issue and its impact,
- steps to reproduce or a proof of concept,
- the `tallyfy version` output and your OS and architecture.

We acknowledge reports within two business days and will keep you updated as we investigate. Tallyfy's general security and compliance posture is documented at <https://tallyfy.com/legal/>.

## Supported versions

Security fixes land in the latest minor release. Please upgrade before reporting an issue you found on an older build:

```sh
tallyfy version
tallyfy update
```

## How the CLI handles credentials

- API tokens are stored in your operating system keychain (macOS Keychain, Windows Credential Manager, libsecret on Linux) under the service name `com.tallyfy.cli`.
- On machines without a keychain (for example, a headless Linux box with no libsecret or D-Bus), the CLI falls back to an AES-256-GCM encrypted file at `~/.tallyfy/credentials.enc`, with its key stored `0600` alongside. This protects against a casual read of the file, not against an attacker who already controls your account. Prefer a real keychain, or supply the token through `TALLYFY_API_TOKEN` or an `apiKeyHelper` script backed by a secret manager.
- Tokens are never written to a settings file, and they are redacted in `--verbose` output and telemetry.
- When your organization's managed settings name an `auth.apiKeyHelper`, its token is always the one in use.

## What managed settings decide

An administrator can put a `managed-settings.json` in a system folder of a computer. `tallyfy config list --show-sources` names the file. Nothing loosens what it sets, and it needs no trust.

- `permissions.deny` blocks a command, and `permissions.ask` asks first. Your own allow rules do not change that. Only an allow rule in the managed settings answers a managed ask rule. `--yes` counts as your answer, as it does for every ask rule.
- When a limit there cannot be read, every command that permission rules cover stops with exit code 4. The message names the file and what is wrong. That holds for the file as a whole, for `auth.forceOrg`, and for everything in `permissions` but the allow rules. `tallyfy doctor`, `tallyfy config` and `tallyfy update` still run. A file that is a link to something that is gone counts as one that cannot be read.
- A key in `permissions` or `auth` there that this version does not know gets a warning, and the rest of the file counts.
- `permissions.defaultMode` decides only for a command that no rule matches, so your own allow rules still count.
- `permissions.allowManagedRulesOnly` makes the managed allow rules the only ones that count. A command that none of them matches is refused. That includes commands that only read, such as `tallyfy blueprint list`, and commands that a managed ask rule names.
- `auth.forceOrg` is the one organization that commands can act in. `tallyfy api` refuses a request that names another one in its path, or in the field `tenant`, `org` or `organization_id` at any level of its query or of its JSON body. It also refuses a request whose query or body it cannot read in full. That part holds with a deny rule, an ask rule or a delete hook too.
- `auth.apiKeyHelper` supplies the API token.
- `update.channel` is the channel that `tallyfy update` installs from. An install that Homebrew manages always gets the stable channel.
- `telemetry.enabled` turns usage telemetry on or off, and `update.autoUpdate` the daily check for a new version. Their environment variables do not change that.

## Settings that wait for trust

A project's `.tallyfy/` folder can come from someone else, for example with a repository you cloned. Until you run `tallyfy trust` in that project, only a short list of settings from its `settings.json` and `settings.local.json` applies. Every other setting waits.

### What applies before you trust a project

These settings can only make the CLI stricter, so they apply at once. This is the whole list:

- `permissions.deny`, the rules that block a command
- `permissions.ask`, the rules that ask you first. They wait when the default mode is `deny`, because there they would open what is blocked.
- `permissions.defaultMode`, when it is at least as strict as your own
- `mcp.disabledServers`, the MCP servers that are turned off. `tallyfy mcp list` marks them, and `tallyfy mcp snippet` refuses them.
- `telemetry.enabled`, when it is `false`
- `update.autoUpdate`, when it is `false`

### What happens to the settings that wait

The CLI prints a warning on stderr that names them, and carries on with your own. That covers `hooks`, `env`, `permissions.allow`, `output`, `telemetry.endpoint`, `update.channel` and everything else that is not on the list above.

A skipped hook does not stop the command. If a project uses a `Pre` hook to block an action, the action goes ahead until you trust the project.

A command that needs one of these settings stops with exit code 2, also with `--dry-run`. It does not go on with your own value, because it would then act somewhere, or as someone, that the project does not mean:

- `baseUrl`, the address that requests and your token are sent to. To name the address yourself, pass `--base-url` or set `TALLYFY_BASE_URL`.
- `org`, the organization that the command acts in. `tallyfy api` and `tallyfy org current` need it too. To name it yourself, pass `--org`.
- `auth.apiKeyHelper`, the command that supplies the API token. To supply the token yourself, pass `--api-key` or set `TALLYFY_API_TOKEN`.

A command does not stop when the project names the value you already use. For `baseUrl`, a slash at the end makes no difference, and an empty value means the default address. A command also does not stop when it needs none of the three, such as `tallyfy config` and `tallyfy trust`. Two commands use the network and still do not stop:

- `tallyfy doctor` checks your own address, and names each value that waits.
- `tallyfy update` asks for releases on your own channel.

Two more files of the project wait:

- `.tallyfy/commands/`: `tallyfy run <name>` refuses a command that only the project has. When your own `~/.tallyfy/commands/` has a command of that name, yours runs, and a warning says that the project's one was skipped.
- `.tallyfy/mcp.json`: `tallyfy mcp snippet` refuses to print a line for you to paste. The root folder of a drive does not count as a project and cannot be trusted. Move a project from there to a folder of its own.

To see what a project would add, run `tallyfy config list --show-sources`, `tallyfy run` and `tallyfy mcp list`. They show the values, the command line of each saved command, and the address and command line of each MCP server. For a hook they show the event and the command or address, and not its `matcher` or `type`. When a saved command has the same name as one of your own, the list shows both. In these tables and in messages, a control character in a value or in the name of a folder is written as an escape, such as `\x1b`. The tables show what the CLI would use. Read the `.tallyfy/` folder itself too before you trust it.

Your user settings (`~/.tallyfy/settings.json`), managed settings, flags and environment variables need no trust. Keys that only managed settings can set, such as `permissions.allowManagedRulesOnly`, never apply from a project, trusted or not.

### What trust covers

Trust belongs to the path of the project folder, with symbolic links resolved. A link that you point at another folder later does not take the trust along. On Windows a directory junction is not resolved. Trust that you give in one belongs to the path of the junction, wherever it leads, so run `tallyfy trust` in the folder itself. Trust stays when the files change, and also when you delete the folder and put another repository at the same path. Whatever arrives there later is trusted, so look at the `.tallyfy/` folder each time a change to it comes in. `tallyfy trust remove` takes the trust away.

Your trust list is in `~/.tallyfy/state.json`, so trusting a project needs a home folder. Where there is none, for example in a container that does not set `HOME`, no project is trusted. The warning and the error then say why, and you can name the values yourself with the flags and variables above.

In CI, run `tallyfy trust` only for branches that the repository's owners control. For a build of someone else's change, such as a pull request from a fork, name the values yourself with `--base-url` or `TALLYFY_BASE_URL`, `--org`, and `--api-key` or `TALLYFY_API_TOKEN`. On a runner that keeps its home folder, trust lasts from one job to the next, so it also covers later builds in the same path.

### HTTP hooks

Hooks of type `http` do not run in this version, from any settings file. They need a list of allowed hosts, and no setting can fill it. The CLI skips them with a warning, and the command carries on.

### Hooks and helpers on Windows

A hook or an `auth.apiKeyHelper` that names a program or a script without a path gets it from your `PATH`, and not from the current folder. For one in the current folder, write `.\name` or its full path.

## Unsigned binaries

Release binaries are not yet code-signed (macOS) or Authenticode-signed (Windows). Verify downloads against the published `checksums.txt` before running them. See [docs/install.md](docs/install.md) for details.
