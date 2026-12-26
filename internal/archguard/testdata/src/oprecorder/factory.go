// Package oprecorder is a provider factory that wires a package with an
// operation marker on chains with and without a registry.
package oprecorder

import (
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/archguard/testdata/src/oprecorder/marked"
	"github.com/stackshy/cloudemu/v2/internal/archguard/testdata/src/oprecorder/plain"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func recording(o *config.Options, rec opdriver.Recorder) *marked.API {
	chain := intercept.New(o, "azure", intercept.WithOperations(rec))

	return marked.NewAPI(&marked.Mock{}, chain, "marked")
}

func unmarked(o *config.Options) *plain.API {
	chain := intercept.New(o, "azure")

	return plain.NewAPI(&plain.Mock{}, chain, "plain")
}

func New(o *config.Options) (a, b *marked.API) {
	chain := intercept.New(o, "azure")

	a = marked.NewAPI(&marked.Mock{}, chain, "marked") // want
	b = marked.NewAPI(&marked.Mock{}, intercept.New(o, "azure"), "marked")

	return a, b
}
