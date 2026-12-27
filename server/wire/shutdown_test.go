package wire_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

func TestShutdown(t *testing.T) {
	if done := wire.Shutdown(context.Background()).Done(); done != nil {
		t.Fatalf("Shutdown of a plain context ends (%v), want one that never does", done)
	}

	shutdown, begin := context.WithCancel(context.Background())
	req := wire.WithShutdown(context.Background(), shutdown)

	if err := wire.Shutdown(req).Err(); err != nil {
		t.Fatalf("Shutdown ended before the shutdown began: %v", err)
	}

	begin()

	if wire.Shutdown(req).Err() == nil {
		t.Fatal("Shutdown did not end when the shutdown began")
	}

	if req.Err() != nil {
		t.Fatal("the shutdown canceled the request context")
	}
}

func TestUntilShutdown(t *testing.T) {
	shutdown, begin := context.WithCancel(context.Background())
	req := wire.WithShutdown(context.Background(), shutdown)

	waiting, cancel := wire.UntilShutdown(req)
	defer cancel()

	if waiting.Err() != nil {
		t.Fatal("the wait ended before the shutdown began")
	}

	begin()
	<-waiting.Done()

	if req.Err() != nil {
		t.Fatal("the shutdown canceled the request context")
	}

	plain, end := wire.UntilShutdown(context.Background())
	end()

	if plain.Err() == nil {
		t.Fatal("cancel did not end the wait")
	}
}
