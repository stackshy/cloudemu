// archguard:path providers/aws/rds/engine.go
package rds

import (
	"context"
	"io"

	"github.com/stackshy/cloudemu/v2/config"
)

type options struct{ DatabaseEngine config.DatabaseEngine }

type mock struct {
	opts   options
	engine config.CacheEngine
	wire   any
}

func (m *mock) reset(ctx context.Context) {
	if r, ok := m.opts.DatabaseEngine.(config.EngineResetter); ok { // want
		_ = r.ResetEngine(ctx)
	}

	if c, ok := m.engine.(io.Closer); ok { // want
		_ = c.Close()
	}

	switch m.cacheEngine().(type) { // want
	case io.Closer:
	}

	if _, ok := m.wire.(config.StorageStater); ok { // want
		return
	}

	if c, ok := m.wire.(io.Closer); ok {
		_ = c.Close()
	}

	switch v := m.wire.(type) {
	case string:
		_ = v
	}
}

func (m *mock) cacheEngine() config.CacheEngine { return m.engine }
