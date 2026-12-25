// Package sdkconfig builds real cloud SDK clients pointed at a CloudEmu server.
//
// It is the one place tests build SDK configuration: fake credentials, the
// emulator endpoint, TLS trust for the emulator's certificate, and transports
// that reach the Azure listener under a workspace or cluster host name. The
// in-process compat suite (internal/compat), the real-user tests in
// cmd/cloudemu and, over time, every other test use it, so there is no second
// copy of a fake credential or an endpoint override.
//
// Nothing here reads the environment, shared config files or real
// credentials: every value is passed in or fixed. The package is test support
// and must never be imported by the cloudemu binary or the library.
//
// EnsureGCPProject and EnsureAzureSubscription are the shared helpers that make
// sure a GCP project or an Azure subscription exists before a test uses it.
package sdkconfig
