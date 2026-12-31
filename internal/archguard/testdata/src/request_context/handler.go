package request_context

import (
	"context"
	"net/http"
	"time"
)

type driver interface {
	Get(ctx context.Context, id string) error
}

func handler(d driver, r *http.Request) {
	_ = d.Get(context.Background(), "a") // want
	_ = d.Get(context.TODO(), "a")       // want

	ctx, cancel := context.WithTimeout(context.Background(), time.Second) // want
	defer cancel()

	_ = d.Get(ctx, "a")

	_ = d.Get(r.Context(), "a")
	_ = d.Get(context.WithoutCancel(r.Context()), "a")
}
