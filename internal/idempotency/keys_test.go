package idempotency

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

const waitLimit = 10 * time.Second

// inBackground runs f and returns a channel that closes when it is done.
func inBackground(f func()) <-chan struct{} {
	done := make(chan struct{})

	go func() {
		defer close(done)
		f()
	}()

	return done
}

func mustFinish(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()

	select {
	case <-done:
	case <-time.After(waitLimit):
		t.Fatalf("%s did not finish", what)
	}
}

// waiters returns how many callers hold or wait for key.
func (k *Keys) waiters(key string) int {
	k.mu.Lock()
	defer k.mu.Unlock()

	if e := k.held[key]; e != nil {
		return e.users
	}

	return 0
}

func waitForUsers(t *testing.T, k *Keys, key string, n int) {
	t.Helper()

	for end := time.Now().Add(waitLimit); k.waiters(key) != n; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("key %s has %d users, want %d", key, k.waiters(key), n)
		}
	}
}

func TestHoldKeysOrdersOneKeyOnly(t *testing.T) {
	var k Keys

	ctx := context.Background()
	release := k.HoldKeys(ctx, "a", "b", "a")

	mustFinish(t, inBackground(func() { k.HoldKeys(ctx, "c")() }), "a holder of another key")

	var order []string

	second := inBackground(func() {
		release := k.HoldKeys(ctx, "b", "c")
		defer release()

		order = append(order, "second")
	})

	waitForUsers(t, &k, "b", 2)

	order = append(order, "first")

	release()
	release() // a second call does nothing
	mustFinish(t, second, "the second holder")

	if len(order) != 2 || order[0] != "first" {
		t.Fatalf("order = %v, want the first holder to finish first", order)
	}

	if len(k.held) != 0 {
		t.Fatalf("%d keys are still in the set after every release", len(k.held))
	}
}

func TestShareKeyWaitsOnlyForHolder(t *testing.T) {
	var k Keys

	ctx := context.Background()
	first := k.ShareKey(ctx, "a")

	mustFinish(t, inBackground(func() { k.ShareKey(ctx, "a")() }), "a second reader")

	held := false
	holder := inBackground(func() {
		release := k.HoldKeys(ctx, "a")
		defer release()

		held = true
	})

	waitForUsers(t, &k, "a", 2)

	if held {
		t.Fatal("the key was held alone while a reader shared it")
	}

	first()
	mustFinish(t, holder, "the holder")
}

// TestWaiterParks proves a caller that waits for a key does not count as a
// running writer, so a capture does not wait for the engine call it waits for.
func TestWaiterParks(t *testing.T) {
	var k Keys

	gate := snapshot.NewGate(config.RealClock{})
	release := k.HoldKeys(context.Background(), "a")

	waiter := inBackground(func() {
		ctx, exit := gate.EnterContext(context.Background(), "waiter")
		defer exit()

		k.HoldKeys(ctx, "a")()

		if len(gate.Writers()) != 1 {
			t.Error("the waiter did not take its write scope back")
		}
	})

	waitForUsers(t, &k, "a", 2)

	for end := time.Now().Add(waitLimit); len(gate.Writers()) != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the waiter still counts as a writer")
		}
	}

	release()
	mustFinish(t, waiter, "the waiter")
}

func TestHoldKeysConcurrently(t *testing.T) {
	var (
		k    Keys
		wg   sync.WaitGroup
		sum  int
		keys = []string{"a", "b"}
	)

	for i := range 50 {
		wg.Add(1)

		go func() {
			defer wg.Done()
			release := k.HoldKeys(context.Background(), keys[i%2], keys[(i+1)%2])
			defer release()

			sum++
		}()
	}

	wg.Wait()

	if sum != 50 {
		t.Fatalf("sum = %d, want 50", sum)
	}
}

func TestTryKeys(t *testing.T) {
	var k Keys
	read := k.ShareKey(t.Context(), "a")
	second := k.TryShareKey("a")
	if second == nil || k.TryHoldKey("a") != nil {
		t.Fatal("readers should exclude only writers")
	}
	read()
	second()
	second()

	write := k.TryHoldKey("a")
	if write == nil || k.TryShareKey("a") != nil || k.TryHoldKey("a") != nil {
		t.Fatal("a writer should exclude both readers and writers")
	}
	write()
	write()
	if len(k.held) != 0 {
		t.Fatalf("unreleased keys: %d", len(k.held))
	}
}
