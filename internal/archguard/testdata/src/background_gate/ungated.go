package background

import (
	"context"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
)

func ungated(o *config.Options, work func(context.Context)) {
	lifecycle.NewGroup().Start(work) // want

	_ = lifecycle.NewPool(o, "sessions", 1, 0, lifecycle.ReadOnly()) // want
	_ = lifecycle.NewPool(o, "deliveries", 1, 0)
}
