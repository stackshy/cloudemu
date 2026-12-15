// Package cloudemu is a local emulator for the AWS, Azure, GCP, OCI and
// Kubernetes APIs that runs in memory.
//
// The usual way to use it is as a server: run the cloudemu serve binary or the
// ghcr.io/stackshy/cloudemu Docker image, then point an app's existing SDK
// clients, CLIs or Terraform at its endpoints through configuration (for
// example AWS_ENDPOINT_URL=http://127.0.0.1:4566). The app's code does not
// change, and no test file or import of this module is needed.
//
// This Go package is for the other two modes, used from Go code that imports
// cloudemu directly: the in-process SDK-compat HTTP server and the typed Go
// API over the in-memory backends.
//
// The repository is organized by role so new services and features slot into
// predictable places:
//
//   - services/<name>: the emulated cloud services. Each holds the Portable API
//     type (e.g. services/storage's storage.Bucket) plus its driver interface
//     under services/<name>/driver.
//
//   - providers/{aws,azure,gcp,oci}: in-memory backends implementing the drivers.
//
//   - server/{aws,azure,gcp,oci}: SDK-compat HTTP servers that speak each cloud's
//     real wire protocol, so unmodified SDK clients drive the backends.
//
//   - cmd/cloudemu: the standalone "cloudemu serve" binary (also shipped as a
//     Docker image) that runs the SDK-compat servers as a long-lived process.
//
//   - features/<name>: cross-cutting capabilities you wrap drivers with:
//     chaos, recorder, metrics, inject, ratelimit, and topology.
//
//   - config, errors: foundational options and the canonical error type.
//
// Every surface builds on the same drivers: the SDK-compat server (in-process
// or standalone via cmd/cloudemu), the Portable API (services/<name>), and the
// cross-cutting features. A behavior implemented in a driver lights up
// across all of them.
package cloudemu
