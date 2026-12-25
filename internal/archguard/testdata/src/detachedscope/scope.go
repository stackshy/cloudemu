package detachedscope

import (
	stdctx "context"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

type worker struct{ gate *snapshot.Gate }

func (w *worker) run(ctx stdctx.Context) {
	_, exit := w.gate.EnterContext(ctx, "ok")
	exit()

	_, exit = w.gate.EnterContext(stdctx.WithoutCancel(ctx), "ok")
	exit()

	_, exit = w.gate.EnterContext(stdctx.Background(), "bad") // want
	exit()
}

func start(g *snapshot.Gate) {
	_, exit := g.EnterContext(stdctx.TODO(), "bad") // want
	defer exit()

	_ = g.Writers()
}
