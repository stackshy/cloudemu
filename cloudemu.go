package cloudemu

// Regenerate the capability coverage docs (docs/coverage/) from the driver
// interfaces and provider factories after changing a driver interface or wiring
// a new service into a provider.
//go:generate go run ./internal/coveragegen

// Regenerate each provider package's interceptor API (intercept_gen.go) from
// its Mock methods. It reads docs/coverage, so it runs after coveragegen.
//go:generate go run ./internal/interceptgen

// Regenerate the GCP numeric-enum tables (server/gcp/*/enums_gen.go) from the
// proto descriptors.
//go:generate go run ./internal/gcpenumgen

// Regenerate the Clone methods (clone_gen.go) of the stored types listed in
// internal/clonegen/types.txt.
//go:generate go run ./internal/clonegen

import (
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	"github.com/stackshy/cloudemu/v2/providers/oci"
)

// NewAWS returns the in-memory AWS emulator backend.
func NewAWS(opts ...config.Option) *aws.Provider {
	return aws.New(opts...)
}

// NewAzure returns the in-memory Azure emulator backend.
func NewAzure(opts ...config.Option) *azure.Provider {
	return azure.New(opts...)
}

// NewGCP returns the in-memory GCP emulator backend.
func NewGCP(opts ...config.Option) *gcp.Provider {
	return gcp.New(opts...)
}

// NewOCI returns the in-memory OCI emulator backend.
func NewOCI(opts ...config.Option) *oci.Provider {
	return oci.New(opts...)
}
