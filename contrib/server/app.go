package main

import (
	"context"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server/serverkit"
)

// app is the batteries-included emulator: a serverkit.App wired with the selected
// real data-plane engines. serverkit owns provider construction, listener
// binding, the shutdown/snapshot lifecycle and the engines (reset and close), so
// this package only assembles the engines and the Config seam.
type app struct {
	cfg appConfig
	kit *serverkit.App
}

// newAppFromOptions builds the serverkit App from an already-assembled option
// set. The shared serveflags.ToServerkitConfig maps the common flags onto
// serverkit.Config and seeds BaseOptions with the identity options
// (account/region/project); the engines among opts go to Config.Engines, so
// serverkit owns them, and the other options to BaseOptions. Keeping
// option-building separate lets tests supply a pre-built engine set so an
// engine can bind a known port.
func newAppFromOptions(cfg *appConfig, opts []config.Option) (*app, error) {
	skc := cfg.ToServerkitConfig(cfg.providers)
	skc.Out = cfg.out

	engines, rest := splitEngineOptions(opts)
	skc.Engines = engines
	skc.BaseOptions = append(skc.BaseOptions, rest...)

	kit, err := serverkit.New(&skc)
	if err != nil {
		return nil, err
	}

	return &app{cfg: *cfg, kit: kit}, nil
}

// splitEngineOptions returns the engines opts set, and the options that set
// no engine.
func splitEngineOptions(opts []config.Option) (serverkit.Engines, []config.Option) {
	var rest []config.Option

	all := config.NewOptions(opts...)

	for _, opt := range opts {
		o := config.NewOptions(opt)
		if o.DatabaseEngine == nil && o.CacheEngine == nil && o.FunctionEngine == nil &&
			o.ComputeEngine == nil && o.ContainerEngine == nil && o.StorageEngine == nil {
			rest = append(rest, opt)
		}
	}

	return serverkit.Engines{
		Database: all.DatabaseEngine, Cache: all.CacheEngine, Function: all.FunctionEngine,
		Compute: all.ComputeEngine, Container: all.ContainerEngine, Storage: all.StorageEngine,
	}, rest
}

// Serve runs the emulator until ctx is canceled, then gracefully shuts down and
// tears down every wired engine. It delegates wholesale to serverkit.
func (a *app) Serve(ctx context.Context) error {
	return a.kit.Serve(ctx)
}

// buildOptions assembles the selected engine options and returns the
// per-capability MODE table for the startup banner. The identity options are
// added by ToServerkitConfig, so this returns the engine options only, which
// newAppFromOptions hands to serverkit as Config.Engines. dockerProbe reports whether the docker
// CLI is available; a Docker-backed engine degrades to in-memory (a MODE row)
// when it is not.
func buildOptions(cfg *appConfig, dockerProbe func() bool) ([]config.Option, []engineMode, error) {
	sel := cfg.engines
	sel.host = cfg.Host

	return sel.buildEngineOptions(dockerProbe)
}
