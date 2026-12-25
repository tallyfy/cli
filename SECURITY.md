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

A project's `.tallyfy/` folder can come from someone else, for example with a repository you cloned. Some of its settings can run a command, change where your requests go or loosen your permission rules. The CLI ignores these until you run `tallyfy trust` in that workspace:

- `hooks`, which run a command before or after an action
- `auth.apiKeyHelper`, which runs a command that supplies the API token
- `env`, the environment variables for those commands
- `baseUrl`, the address that requests and your token are sent to
- `telemetry`, which sends usage data to an address
- `permissions.allow` and `permissions.ask`, whose rules can take away a confirmation or a block that your own settings ask for
- `permissions.defaultMode`, when it is less strict than your own

This holds for `.tallyfy/settings.json` and `.tallyfy/settings.local.json`. When the CLI ignores one of them, it says so on stderr. The same settings always apply from your user settings (`~/.tallyfy/settings.json`) and from managed settings. So do the `--base-url` flag and the `TALLYFY_BASE_URL` environment variable. Settings that only tighten also apply without trust: `permissions.deny` and a stricter `permissions.defaultMode`. So do the other project settings, such as `org` and `output`.

Commands saved in the project's `.tallyfy/commands/` also wait. Until you trust the workspace, `tallyfy run <name>` refuses to run them and says so. Commands in your own `~/.tallyfy/commands/` always run.

Trust belongs to the folder. The workspace stays trusted when its files change later, so look at the `.tallyfy/` folder after you pull a change to it. `tallyfy trust remove` takes the trust away.

HTTP hooks must additionally pass a configured host allowlist, which is re-checked on every redirect hop.

## Unsigned binaries

Release binaries are not yet code-signed (macOS) or Authenticode-signed (Windows). Verify downloads against the published `checksums.txt` before running them. See [docs/install.md](docs/install.md) for details.
