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

## Settings that wait for trust

A project's `.tallyfy/` folder can come from someone else, for example with a repository you cloned. Until you run `tallyfy trust` in that project, its `settings.json` and `settings.local.json` can only make the CLI stricter. They cannot run a program, loosen one of your rules, or change where your requests go or who sends them.

### What happens until you trust a project

The CLI skips these settings, prints a warning on stderr and carries on with your own:

- `hooks`, which run a command before or after an action
- `env`, the environment variables for hooks and for `auth.apiKeyHelper`
- `permissions.allow`, whose rules let a command through without a question
- `permissions.defaultMode`, when it is less strict than your own
- `telemetry.enabled` set to `true`, and `telemetry.endpoint`, the address for usage data
- `update.channel`, which chooses the releases that `tallyfy update` installs

A skipped hook does not stop the command. If a project uses a `Pre` hook to block an action, the action goes ahead until you trust the project.

A command that needs one of these settings stops with exit code 2. It does not go on with your own value, because it would then act somewhere, or as someone, that the project does not mean:

- `baseUrl`, the address that requests and your token are sent to. To name the address yourself, pass `--base-url` or set `TALLYFY_BASE_URL`.
- `org`, the organization that the command acts in. To name it yourself, pass `--org`.
- `auth.apiKeyHelper`, the command that supplies the API token. To supply the token yourself, pass `--api-key` or set `TALLYFY_API_TOKEN`.

Nothing stops when the project names the value you already use. Commands that send no request, such as `tallyfy config` and `tallyfy trust`, do not stop either.

These settings apply at once, because they only tighten your own: `permissions.deny`, `permissions.ask`, a stricter `permissions.defaultMode`, and `telemetry.enabled` set to `false`. There is one exception. When the default mode is `deny`, ask rules wait for trust, because there they would open what is blocked.

Two more files of the project wait:

- `.tallyfy/commands/`: `tallyfy run <name>` refuses a command that only the project has. When your own `~/.tallyfy/commands/` has a command of that name, yours runs, and a warning says that the project's one was skipped.
- `.tallyfy/mcp.json`: `tallyfy mcp snippet` refuses to print a line for you to paste.

Your user settings (`~/.tallyfy/settings.json`), managed settings, flags and environment variables need no trust. Keys that only managed settings can set, such as `permissions.allowManagedRulesOnly`, never apply from a project, trusted or not.

### What trust covers

Trust belongs to the path of the project folder. It stays when the files change, and also when you delete the folder and put another repository at the same path. Whatever arrives there later is trusted, so look at the `.tallyfy/` folder each time a change to it comes in. `tallyfy trust remove` takes the trust away.

In CI, run `tallyfy trust` only for branches that the repository's owners control. For a build of someone else's change, such as a pull request from a fork, name the values yourself with `--base-url` or `TALLYFY_BASE_URL`, `--org`, and `--api-key` or `TALLYFY_API_TOKEN`. On a runner that keeps its home folder, trust lasts from one job to the next, so it also covers later builds in the same path.

### HTTP hooks

Hooks of type `http` do not run in this version, from any settings file. They need a list of allowed hosts, and no setting can fill it. The CLI skips them with a warning, and the command carries on.

## Unsigned binaries

Release binaries are not yet code-signed (macOS) or Authenticode-signed (Windows). Verify downloads against the published `checksums.txt` before running them. See [docs/install.md](docs/install.md) for details.
