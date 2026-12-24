# Security Policy

## Supported Versions

| Version | Supported          |
|---------|--------------------|
| latest  | :white_check_mark: |

## Reporting a Vulnerability

If you discover a security vulnerability in CloudEmu, please report it responsibly.

**Do NOT open a public GitHub issue for security vulnerabilities.**

Instead, please email **[connect@cloudemu.info](mailto:connect@cloudemu.info)** with:

- A description of the vulnerability
- Steps to reproduce the issue
- Any potential impact

We will acknowledge receipt within 48 hours and aim to provide a fix within 7 days for critical issues.

## Bug Bounty

CloudEmu is a free, open-source project and does not run a bug bounty program. We cannot offer payment or rewards for reports. With your permission, we credit reporters in the release notes and in the security advisory for the fix.

## Scope

CloudEmu is an in-memory local emulator and does not handle production traffic, secrets, or real cloud credentials. However, we still take security seriously in the following areas:

- **Code injection** via user-provided inputs (policy documents, filter patterns)
- **Denial of service** via unbounded memory allocation
- **Dependency vulnerabilities** in Go modules

## Best Practices for Users

- Never use CloudEmu in production environments — it is designed for local development and testing only
- Do not commit real cloud credentials in test files
- Keep your Go dependencies up to date with `go get -u ./...`
