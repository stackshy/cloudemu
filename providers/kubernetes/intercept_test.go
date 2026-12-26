package kubernetes

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// callLog is an interceptor that notes every call and answers err, if set,
// in its place.
type callLog struct {
	mu    sync.Mutex
	calls []config.Call
	err   error
}

func (l *callLog) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	l.mu.Lock()
	l.calls = append(l.calls, *c)
	l.mu.Unlock()

	if l.err != nil {
		return l.err
	}

	return next(ctx)
}

func (l *callLog) operations() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	out := make([]string, 0, len(l.calls))
	for i := range l.calls {
		out = append(out, l.calls[i].Operation)
	}

	return out
}

// engineCalls runs each engine method once and returns their errors by name.
func engineCalls(api *APIServer, uid string) map[string]error {
	ctx := context.Background()
	out := map[string]error{}

	_, out["Do"] = api.Do(ctx, uid, Request{Verb: VerbList, Version: "v1", Resource: "configmaps", Namespace: "default"})

	w, err := api.Watch(ctx, uid, Request{Verb: VerbWatch, Version: "v1", Resource: "configmaps", Namespace: "default"})
	out["Watch"] = err

	if err == nil {
		w.Close()
	}

	out["Exec"] = api.Exec(ctx, uid, ExecRequest{Namespace: "default", Pod: "missing"},
		func() (Streams, error) { return Streams{}, errors.New("opened streams of a missing pod") })

	_, out["Discovery"] = api.Discovery(ctx, uid)

	return out
}

func TestEngineIntercepted(t *testing.T) {
	denied := cerrors.New(cerrors.PermissionDenied, "denied by the chain")
	log := &callLog{err: denied}
	api := NewAPIServer(config.WithInterceptors(log))
	uid, state := api.RegisterCluster()

	for name, err := range engineCalls(api, uid) {
		if !errors.Is(err, denied) {
			t.Errorf("%s = %v, want the interceptor's error", name, err)
		}
	}

	seen := len(log.operations())

	if !api.VerifyToken(uid, state.token) {
		t.Error("VerifyToken refused the cluster's own token")
	}

	if n := len(log.operations()); n != seen {
		t.Errorf("VerifyToken reached the chain: %d calls, want %d", n, seen)
	}
}

func TestEngineInterceptedConcurrently(t *testing.T) {
	log := &callLog{}
	api := NewAPIServer(config.WithInterceptors(log))
	uid, _ := api.RegisterCluster()

	const workers = 8

	var wg sync.WaitGroup

	for range workers {
		wg.Go(func() {
			errs := engineCalls(api, uid)
			if errs["Do"] != nil || errs["Watch"] != nil || errs["Discovery"] != nil || !cerrors.IsNotFound(errs["Exec"]) {
				t.Errorf("engine calls: %v", errs)
			}
		})
	}

	wg.Wait()

	if n := len(log.operations()); n != workers*4 {
		t.Errorf("the chain saw %d calls, want %d", n, workers*4)
	}
}

func TestOperationLabels(t *testing.T) {
	clock := config.NewFakeClock(config.RealClock{}.Now())
	log := &callLog{err: cerrors.New(cerrors.Unavailable, "stop")}
	api := NewAPIServer(config.WithClock(clock), config.WithInterceptors(log))
	uid, _ := api.RegisterCluster()
	ctx := context.Background()

	_, _ = api.Do(ctx, uid, Request{Verb: VerbGet, Version: "v1", Resource: "configmaps", Namespace: "default", Name: "c"})
	_, _ = api.Do(ctx, uid, Request{Verb: VerbUpdate, Group: "apps", Version: "v1", Resource: "deployments", Subresource: "scale"})
	_, _ = api.Watch(ctx, uid, Request{Verb: VerbWatch, Version: "v1", Resource: "pods"})
	_ = api.Exec(ctx, uid, ExecRequest{Namespace: "default", Pod: "p"}, nil)
	_ = api.Exec(ctx, uid, ExecRequest{Namespace: "default", Pod: "p", Attach: true}, nil)
	_, _ = api.Discovery(ctx, uid)

	want := []string{
		"get configmaps", "update deployments/scale", "watch pods", "create pods/exec", "create pods/attach", "discovery",
	}
	if got := log.operations(); !slices.Equal(got, want) {
		t.Fatalf("operations = %q, want %q", got, want)
	}

	for i := range log.calls {
		c := &log.calls[i]
		if c.Cloud != "kubernetes" || c.Service != "kubernetes" || c.Native != "kubernetes" || !c.CanFail || !c.Start.Equal(clock.Now()) {
			t.Errorf("%s: cloud %q, service %q, native %q, can fail %v, start %v", c.Operation, c.Cloud, c.Service, c.Native, c.CanFail, c.Start)
		}
	}
}
