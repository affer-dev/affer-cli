# Security Policy

## Reporting a vulnerability

Please do **not** open a public issue for a security vulnerability.

Report vulnerabilities privately through GitHub Security Advisories for this repository:
<https://github.com/affer-dev/affer-cli/security/advisories/new>

Include:

- affected version and platform;
- exact reproduction steps or proof of concept;
- impact and attacker model;
- relevant configuration (for example MCP servers, permission mode, hooks, or server settings).

We will acknowledge reports as soon as practical, investigate, and coordinate a fix and disclosure timeline with the reporter.

## Scope

Security-sensitive areas include:

- workspace file access and patch/write/edit safeguards;
- shell command execution, permission modes, hooks, MCP servers, and LSP servers;
- secret storage and environment-variable inheritance;
- prompt attachments and path traversal;
- the local HTTP server and bearer-token handling;
- telemetry privacy and path redaction;
- npm binary installation and upgrade/release integrity.

## Operational recommendations

- Do not run untrusted projects in `bypassPermissions` mode.
- Review project `affer.json` files before trusting them; trusted project configuration can define commands, hooks, MCP servers, and LSP servers.
- Keep permission rules restrictive for networked or destructive shell commands.
- Store provider keys in the OS/user config rather than committing them to a repository.
- Treat MCP and LSP servers as executable code supply-chain dependencies.
- Bind `affer serve` only to localhost unless you understand the exposure. Its token is stored with owner-only permissions, but network exposure still increases risk.

## Supported versions

Security fixes are applied to the latest released version. Older releases may not receive backports while the project is pre-1.0.
