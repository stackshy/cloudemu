# Security Policy

## Reporting a Vulnerability

Found a security problem in CloudEmu? Please don't open a public issue. Write to [connect@cloudemu.info](mailto:connect@cloudemu.info) and tell us what the problem is, how to reproduce it and what somebody could do with it.

You get an answer within 48 hours. For a critical problem we aim to have a fix within 7 days.

## Supported Versions

We fix the latest release. If you use an older one, please update.

## Scope

CloudEmu is a cloud for your own machine. It isn't made for production traffic or real credentials. We still want to know if someone can:

- run code through something they send, such as a policy document or a filter pattern
- make it use memory without a limit
- get at you through one of our Go dependencies

## Bug Bounty

CloudEmu is free and open source, and we can't pay for reports. If you like, we name you in the release notes and in the security advisory of the fix.

## Using it safely

- Use it for development and tests, never in production.
- Don't put real cloud credentials into test files.
- Keep your Go dependencies up to date with `go get -u ./...`.
