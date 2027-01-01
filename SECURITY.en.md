# Security Policy

> [简体中文](SECURITY.md) | **English**

## Supported versions

Only the latest version (`main` and the latest Release) receives security fixes.

## Reporting a vulnerability

**Please do not disclose vulnerability details in public issues.**

Report privately through GitHub Security Advisories:

<https://github.com/minhyannv/desktop-agent/security/advisories/new>

Please include as much as possible of:

- Affected version or commit, and reproduction steps;
- Impact description (e.g. arbitrary file read, approval bypass, secrets leaking into logs or subprocesses);
- Your environment (OS, build method) and any suggested fix.

We will keep you updated in the GitHub Security Advisory once confirmed, and credit you after the fix is released (if you wish to be named).

## Scope

desktop-agent is a local desktop Agent that can read and write workspace files and run external commands. Areas of particular interest:

- **Permission and approval bypass**: bypassing hard-deny rules, tool approval or out-of-workspace approval, or expanding privileges through script hooks / subagents / scheduled tasks.
- **Path and workspace escape**: reading or writing files outside the workspace and data directory via symlinks, junctions, relative paths or special filenames, or making model-generated artifacts, transcripts etc. land at arbitrary paths.
- **Secrets and privacy**: API keys, SMTP passwords or similar written to logs, plaintext config, exported backups, subprocess environments (`safeenv`), or sent to models/third parties that should not receive them.
- **Network egress constraints**: bypassing `netguard` to reach loopback, private, cloud metadata addresses, or the protocol/redirect validation of plugin marketplace Git downloads.
- **Plugin and skill supply chain**: malicious skill packages or marketplace sources causing arbitrary file writes, symlink escapes, out-of-bounds reads or code execution.

Out of scope:

- bash commands the user explicitly approved and their consequences (including relative-path writes after `cd`, inline interpreter code and other documented static-analysis boundaries);
- vulnerabilities in dependencies (MyGo, onevra, MCP Go SDK, etc.) — report them upstream;
- UI or copy issues with no actual security impact (submit a normal issue).
