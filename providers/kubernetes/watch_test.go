// Watch tests: the broadcaster on its own, then the engine's event streams.
// The HTTP framing is tested in server/kubernetes.

package kubernetes

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestBroadcaster_PublishToSubscriber(t *testing.T) {
	b := newBroadcaster()
	sub := b.subscribe("ns-a")

	b.publish(EventAdded, "ns-a", "obj-1")

	ev := mustReceive(t, sub, time.Second)
	if ev.Type != EventAdded || ev.Object != "obj-1" {
		t.Fatalf("got %+v, want {ADDED, obj-1}", ev)
	}
}

func TestBroadcaster_NamespaceFilter(t *testing.T) {
	b := newBroadcaster()

	scoped := b.subscribe("ns-a")
	cluster := b.subscribe("") // all namespaces

	b.publish(EventAdded, "ns-a", "in-a")
	b.publish(EventAdded, "ns-b", "in-b")

	// Scoped sub only sees ns-a events.
	ev := mustReceive(t, scoped, time.Second)
	if ev.Object != "in-a" {
		t.Fatalf("scoped first event: got %+v, want in-a", ev)
	}

	if got, ok := tryReceive(scoped, 50*time.Millisecond); ok {
		t.Fatalf("scoped sub saw cross-namespace event: %+v", got)
	}

	// Cluster-wide sub sees both.
	seen := map[string]bool{}

	for i := 0; i < 2; i++ {
		ev := mustReceive(t, cluster, time.Second)

		obj, ok := ev.Object.(string)
		if !ok {
			t.Fatalf("cluster-wide event object is not string: %+v", ev.Object)
		}

		seen[obj] = true
	}

	if !seen["in-a"] || !seen["in-b"] {
		t.Fatalf("cluster-wide sub missed events: seen=%v", seen)
	}
}

func TestBroadcaster_ExpiresPastWindow(t *testing.T) {
	b := newBroadcaster()
	sub := b.subscribe("")

	defer close(sub.done)

	// A watcher that reads nothing may fall a full window behind.
	for i := range watchSubscriberBuffer + watchWindow {
		b.publish(EventAdded, "", i)
	}

	select {
	case <-sub.overflow:
		t.Fatal("expired inside the window")
	default:
	}

	b.publish(EventAdded, "", -1)

	select {
	case <-sub.overflow:
	default:
		t.Fatal("not expired past the window")
	}
}

func TestBroadcaster_BurstKeepsOrder(t *testing.T) {
	b := newBroadcaster()
	sub := b.subscribe("")

	defer close(sub.done)

	const burst = watchSubscriberBuffer * 100

	for i := range burst {
		b.publish(EventAdded, "", i)
	}

	for i := range burst {
		if ev := mustReceive(t, sub, time.Second); ev.Object != i {
			t.Fatalf("event %d = %v", i, ev.Object)
		}
	}
}

func TestBroadcaster_PrunesClosedSubscribers(t *testing.T) {
	b := newBroadcaster()
	alive := b.subscribe("")
	stale := b.subscribe("")
	close(stale.done) // what closing a watch does

	b.publish(EventAdded, "", "x")

	// alive should get the event.
	ev := mustReceive(t, alive, time.Second)
	if ev.Object != "x" {
		t.Fatalf("alive sub: got %+v", ev)
	}

	// stale should have been pruned on the publish pass; len(b.subs) == 1.
	b.mu.Lock()
	got := len(b.subs)
	b.mu.Unlock()

	if got != 1 {
		t.Fatalf("subs after prune: got %d, want 1", got)
	}
}

func TestBroadcaster_ConcurrentPublishersAndSubscribers(t *testing.T) {
	b := newBroadcaster()

	const (
		subs       = 4
		eventsPerN = 32
	)

	subscribers := make([]*subscriber, subs)
	for i := range subscribers {
		subscribers[i] = b.subscribe("")
	}

	var wg sync.WaitGroup

	wg.Add(1)

	go func() {
		defer wg.Done()

		for i := 0; i < eventsPerN; i++ {
			b.publish(EventAdded, "", i)
		}
	}()

	wg.Wait()

	// Every subscriber should see all events (buffer is bigger than count).
	for i, sub := range subscribers {
		got := 0

	drain:
		for {
			select {
			case <-sub.ch:
				got++
			case <-time.After(100 * time.Millisecond):
				break drain
			}
		}

		if got != eventsPerN {
			t.Fatalf("subscriber %d: got %d events, want %d", i, got, eventsPerN)
		}
	}
}

// newTestStream is a watch on sub that replays items first.
func newTestStream[T any](ctx context.Context, sub *subscriber, items []T) *watchStream[T] {
	ctx, cancel := context.WithCancel(ctx)

	return &watchStream[T]{
		clock: config.RealClock{}, sub: sub, done: ctx.Done(), cancel: cancel,
		view: newWatchView[T](nil, items), replay: items,
	}
}

func TestWatchStream_InitialSnapshotAndLiveEvents(t *testing.T) {
	b := newBroadcaster()
	sub := b.subscribe("")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := newTestStream(ctx, sub, []string{"seed-1", "seed-2"})

	b.publish(EventAdded, "", "live")

	for _, want := range []string{"seed-1", "seed-2", "live"} {
		ev, ok := w.Next()
		if !ok || ev.Type != EventAdded || ev.Object != want || ev.At.IsZero() {
			t.Fatalf("Next = %+v %v, want ADDED %s", ev, ok, want)
		}
	}

	cancel()

	if ev, ok := w.Next(); ok {
		t.Fatalf("event after the context ended: %+v", ev)
	}

	w.Close()

	select {
	case <-sub.done:
	default:
		t.Fatal("Close did not release the subscriber")
	}
}

// The ERROR event must carry the metav1.Status as the event object itself
// (kind Status, code 410, reason Expired), the shape client-go's reflector
// turns into a relist, instead of silently dropping events and leaving the
// client's cache permanently divergent. It ends the watch.
func TestWatchStream_OverflowEndsWith410(t *testing.T) {
	b := newBroadcaster()
	sub := b.subscribe("")

	for range watchSubscriberBuffer + watchWindow + 1 {
		b.publish(EventAdded, "", unstructuredNode("n"))
	}

	w := newTestStream[unstructured.Unstructured](context.Background(), sub, nil)
	defer w.Close()

	// Next may return buffered events first, whichever order its select picks
	// them and the overflow signal in.
	var last Event

	for {
		ev, ok := w.Next()
		if !ok {
			break
		}

		last = ev
	}

	st, ok := last.Object.(*metav1.Status)
	if !ok || last.Type != EventError || st.Kind != "Status" || st.Code != http.StatusGone || st.Reason != "Expired" {
		t.Fatalf("last event = %+v", last)
	}
}

func TestWatchTypedAndRegistryKinds(t *testing.T) {
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()

	for _, tc := range []struct {
		req  Request
		kind string
	}{
		{Request{Resource: "namespaces"}, "Namespace"},
		{Request{Resource: "configmaps"}, "ConfigMap"},
		{Request{Resource: "configmaps", Namespace: "default"}, "ConfigMap"},
		{Request{Resource: "pods", Namespace: "default"}, "Pod"},
		{Request{Resource: "secrets", Namespace: "default"}, "Secret"},
		{Request{Resource: "serviceaccounts", Namespace: "default"}, "ServiceAccount"},
		{Request{Resource: "services", Namespace: "default"}, "Service"},
		{Request{Resource: "endpoints", Namespace: "default"}, "Endpoints"},
		{Request{Group: "apps", Resource: "deployments", Namespace: "default"}, "Deployment"},
		{Request{Resource: "nodes"}, "Node"},
		{Request{Group: "batch", Resource: "jobs", Namespace: "default"}, "Job"},
	} {
		tc.req.Verb, tc.req.Version = VerbWatch, "v1"

		w, err := api.Watch(context.Background(), uid, tc.req)
		if err != nil {
			t.Fatalf("watch %s: %v", tc.req.Resource, err)
		}

		if got := w.Kind(); got.Kind != tc.kind || got.Group != tc.req.Group {
			t.Errorf("watch %s is of %v, want %s", tc.req.Resource, got, tc.kind)
		}

		w.Close()
	}
}

func TestWatchRefusals(t *testing.T) {
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()

	for name, tc := range map[string]struct {
		uid    string
		req    Request
		wantIs func(error) bool
	}{
		"unknown cluster":    {"none", Request{Version: "v1", Resource: "pods"}, cerrors.IsNotFound},
		"kind with no watch": {uid, Request{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"}, isNotWatched},
		"unknown kind":       {uid, Request{Version: "v1", Resource: "nopes"}, isNotWatched},
		"wrong version":      {uid, Request{Version: "v2", Resource: "pods"}, isNotWatched},
		"one object":         {uid, Request{Version: "v1", Resource: "nodes", Name: "n"}, isNotWatched},
		"typed kind without its namespace": {
			uid, Request{Version: "v1", Resource: "pods", Namespace: "none"}, isNotWatched,
		},
		"registry kind without its namespace": {
			uid, Request{Group: "batch", Version: "v1", Resource: "jobs", Namespace: "none"}, cerrors.IsNotFound,
		},
		"bad selector": {
			uid, Request{Version: "v1", Resource: "pods", Options: Options{LabelSelector: "a in ("}}, cerrors.IsInvalidArgument,
		},
	} {
		tc.req.Verb = VerbWatch

		if w, err := api.Watch(context.Background(), tc.uid, tc.req); w != nil || !tc.wantIs(err) {
			t.Errorf("%s: %v %v", name, w, err)
		}
	}
}

func isNotWatched(err error) bool { return errors.Is(err, ErrNotWatched) }

// A watch with a selector streams only matching objects, in the replay and
// live, so informer caches never hold others.
func TestWatch_LabelSelectorFiltersStream(t *testing.T) {
	ctx := context.Background()
	api := NewAPIServer()
	uid, state := api.RegisterCluster()

	pod := func(name, app string) *corev1.Pod {
		return &corev1.Pod{
			TypeMeta:   metav1.TypeMeta{Kind: "Pod", APIVersion: "v1"},
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", Labels: map[string]string{"app": app}},
		}
	}

	state.mu.Lock()
	state.pods["default/pod-a"], state.pods["default/pod-b"] = pod("pod-a", "a"), pod("pod-b", "b")
	state.mu.Unlock()

	w, err := api.Watch(ctx, uid, Request{
		Verb: VerbWatch, Version: "v1", Resource: "pods", Namespace: "default", Options: Options{LabelSelector: "app=a"},
	})
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	defer w.Close()

	state.wPods.publish(EventAdded, "default", *pod("live-b", "b"))
	state.wPods.publish(EventAdded, "default", *pod("live-a", "a"))

	for _, want := range []string{"pod-a", "live-a"} {
		ev, _ := w.Next()
		if got, ok := ev.Object.(corev1.Pod); !ok || got.Name != want {
			t.Fatalf("Next = %+v, want pod %s", ev, want)
		}
	}
}

// A resuming client already holds the current state, so it is not replayed,
// and timeoutSeconds ends the watch.
func TestWatch_ResumeBookmarkAndTimeout(t *testing.T) {
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()

	open := func(opts Options) Watch {
		opts.TimeoutSeconds = 1

		w, err := api.Watch(context.Background(), uid, Request{Verb: VerbWatch, Version: "v1", Resource: "namespaces", Options: opts})
		if err != nil {
			t.Fatalf("Watch: %v", err)
		}

		return w
	}

	w := open(Options{ResourceVersion: "100000", AllowWatchBookmarks: true})
	defer w.Close()

	ev, _ := w.Next()

	bm, ok := ev.Object.(*metav1.PartialObjectMetadata)
	if !ok || ev.Type != EventBookmark || bm.Kind != "Namespace" || bm.ResourceVersion == "" || len(bm.Annotations) != 0 {
		t.Fatalf("first event of a resuming watch = %+v", ev)
	}

	if ev, ok := w.Next(); ok {
		t.Fatalf("event in a quiet watch: %+v", ev)
	}

	// A WatchList replays, and its bookmark says the replay is over.
	w = open(Options{ResourceVersion: "100000", SendInitialEvents: true})
	defer w.Close()

	for {
		ev, ok := w.Next()
		if !ok {
			t.Fatal("no bookmark after the replay")
		}

		if ev.Type == EventAdded {
			continue
		}

		if bm, ok := ev.Object.(*metav1.PartialObjectMetadata); !ok || bm.Annotations[metav1.InitialEventsAnnotationKey] != "true" {
			t.Fatalf("event after the replay = %+v", ev)
		}

		break
	}
}

func TestWatchResume(t *testing.T) {
	for _, tc := range []struct {
		opts Options
		want bool
	}{
		{Options{}, false},
		{Options{ResourceVersion: "0"}, false},
		{Options{ResourceVersion: "15"}, true},
		{Options{ResourceVersion: "15", SendInitialEvents: true}, false},
	} {
		if got := (&Request{Options: tc.opts}).resumesWatch(); got != tc.want {
			t.Errorf("resumesWatch(%+v) = %v, want %v", tc.opts, got, tc.want)
		}
	}
}

func TestDiscoveryListsWhatTheClusterServes(t *testing.T) {
	ctx := context.Background()
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()

	names := func() map[string]APIResource {
		d, err := api.Discovery(ctx, uid)
		if err != nil {
			t.Fatalf("Discovery: %v", err)
		}

		if d.Version.GitVersion != "v"+defaultKubernetesVersion || d.Groups[0].Name != "" {
			t.Fatalf("version %q, first group %q", d.Version.GitVersion, d.Groups[0].Name)
		}

		out := map[string]APIResource{}

		for _, g := range d.Groups {
			for _, v := range g.Versions {
				for _, r := range v.Resources {
					out[strings.Trim(g.Name+"/"+v.Version+"/"+r.Name, "/")] = r
				}
			}
		}

		return out
	}

	before := names()
	for _, want := range []string{
		"v1/pods", "apps/v1/deployments/scale", "batch/v1/jobs", "metrics.k8s.io/v1beta1/nodes",
		"authorization.k8s.io/v1/subjectaccessreviews", "policy/v1/poddisruptionbudgets",
	} {
		if before[want].Kind == "" {
			t.Errorf("discovery has no %s", want)
		}
	}

	crd := `{"apiVersion":"apiextensions.k8s.io/v1","kind":"CustomResourceDefinition","metadata":{"name":"widgets.ex.io"},` +
		`"spec":{"group":"ex.io","scope":"Namespaced","names":{"plural":"widgets","kind":"Widget"},` +
		`"versions":[{"name":"v1","served":true,"storage":true}]}}`
	if _, err := api.Do(ctx, uid, Request{
		Verb: VerbCreate, Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions", Body: []byte(crd),
	}); err != nil {
		t.Fatalf("create the CRD: %v", err)
	}

	if got := names()["ex.io/v1/widgets"]; got.Kind != "Widget" || !got.Namespaced {
		t.Errorf("the CRD's resource = %+v", got)
	}

	if _, err := api.Discovery(ctx, "none"); !cerrors.IsNotFound(err) {
		t.Errorf("unknown cluster: %v", err)
	}
}

func TestDiscoveryCategories(t *testing.T) {
	ctx := context.Background()
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()

	check := func(group, name string, want ...string) {
		t.Helper()

		// The second read must not see what the first one's caller wrote.
		for range 2 {
			d, err := api.Discovery(ctx, uid)
			if err != nil {
				t.Fatalf("Discovery: %v", err)
			}

			found := false

			for _, g := range d.Groups {
				for _, v := range g.Versions {
					for _, r := range v.Resources {
						if g.Name != group || r.Name != name {
							continue
						}

						found = true

						if !slices.Equal(r.Categories, want) {
							t.Errorf("%s/%s categories = %v, want %v", group, name, r.Categories, want)
						}

						for i := range r.Categories {
							r.Categories[i] = "changed"
						}
					}
				}
			}

			if !found {
				t.Errorf("discovery has no %s/%s", group, name)
			}
		}
	}

	applyCRD := func(verb, categories string) {
		t.Helper()

		crd := `{"apiVersion":"apiextensions.k8s.io/v1","kind":"CustomResourceDefinition","metadata":{"name":"widgets.ex.io"},` +
			`"spec":{"group":"ex.io","scope":"Namespaced","names":{"plural":"widgets","kind":"Widget","categories":` + categories + `},` +
			`"versions":[{"name":"v1","served":true,"storage":true}]}}`

		req := Request{Verb: verb, Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions", Body: []byte(crd)}
		if verb == VerbUpdate {
			req.Name = "widgets.ex.io"
		}

		if _, err := api.Do(ctx, uid, req); err != nil {
			t.Fatalf("%s the CRD: %v", verb, err)
		}
	}

	check("", "pods", "all")
	check("", "configmaps")
	check("apps", "replicasets", "all")

	applyCRD(VerbCreate, `["all"]`)
	check("ex.io", "widgets", "all")

	widget := `{"apiVersion":"ex.io/v1","kind":"Widget","metadata":{"name":"w"}}`
	if _, err := api.Do(ctx, uid, Request{
		Verb: VerbCreate, Group: "ex.io", Version: "v1", Resource: "widgets", Namespace: "default", Body: []byte(widget),
	}); err != nil {
		t.Fatalf("create the widget: %v", err)
	}

	applyCRD(VerbUpdate, `["gadgets","tools"]`)
	check("ex.io", "widgets", "gadgets", "tools")

	if _, err := api.Do(ctx, uid, Request{
		Verb: VerbGet, Group: "ex.io", Version: "v1", Resource: "widgets", Namespace: "default", Name: "w",
	}); err != nil {
		t.Errorf("the widget after the update: %v", err)
	}
}

// helpers

func mustReceive(t *testing.T, sub *subscriber, deadline time.Duration) Event {
	t.Helper()

	select {
	case ev := <-sub.ch:
		return ev
	case <-time.After(deadline):
		t.Fatalf("subscriber: no event within %s", deadline)

		return Event{}
	}
}

func tryReceive(sub *subscriber, deadline time.Duration) (Event, bool) {
	select {
	case ev := <-sub.ch:
		return ev, true
	case <-time.After(deadline):
		return Event{}, false
	}
}

func unstructuredNode(name string) unstructured.Unstructured {
	return unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Node",
		"metadata":   map[string]any{"name": name},
	}}
}
