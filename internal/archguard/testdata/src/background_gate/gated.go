package background

import (
	"context"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
)

func gated(o *config.Options, work func(context.Context)) {
	lifecycle.NewGroup().Start(func(ctx context.Context) {
		ctx, exit := o.StateGate.EnterOwned(ctx, ctx.Done(), "job")
		defer exit()

		work(ctx)
	})
}
