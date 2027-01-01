package seedctx

import "context"

type key struct{}

func WithInstanceNames(ctx context.Context) context.Context {
	return context.WithValue(ctx, key{}, true)
}

func InstanceNames(ctx context.Context) bool {
	enabled, _ := ctx.Value(key{}).(bool)

	return enabled
}
