package fixture

import (
	stdctx "context"
)

type mock struct{ run func(stdctx.Context) }

func (m *mock) Detached() {
	m.run(stdctx.Background()) // want
	m.run(stdctx.TODO())       // want
}

func (m *mock) Passed(ctx stdctx.Context) {
	m.run(ctx)
	m.run(stdctx.WithoutCancel(ctx))
}
