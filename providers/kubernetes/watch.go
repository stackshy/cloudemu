package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// ErrNotWatched reports a request that asks for a watch on something its kind
// does not serve one for.
var ErrNotWatched = errors.New("k8s api: not a watch")

// Watch is an open watch on a collection: the current state unless the client
// resumes, then every change to it.
type Watch interface {
	// Kind is the kind of the watched objects.
	Kind() schema.GroupKind
	// Next waits for the next event. It returns false once the watch is over:
	// its context ended, it timed out, or it sent an ERROR event.
	Next() (Event, bool)
	// Close releases the watch. Call it once, after the last Next.
	Close()
}

// Event is one event of a watch. Object is shared with other watchers, so the
// receiver must not change it.
type Event struct {
	Type   string
	Object any
	// At is the cluster's time of the event, which the ages in a Table are
	// relative to.
	At time.Time
}

// watch opens the watch a request asks for: a typed kind's on its
// broadcaster, a registry-backed kind's on its store's. A watch the kind's
// handler would refuse (wrong group or version, missing namespace) is not
// opened, so the caller gets that handler's answer.
func (s *ClusterState) watch(ctx context.Context, req *Request) (Watch, error) {
	if s.typedDo(req.Resource) != nil {
		return s.watchTypedKind(ctx, req)
	}

	st := s.reg.getStore(req.Group, req.Version, req.Resource)
	if st == nil || req.Name != "" {
		return nil, ErrNotWatched
	}

	if st.def.namespaced && req.Namespace != "" && !s.namespaceExists(req.Namespace) {
		return nil, notFound("k8s api: namespace not found: " + req.Namespace)
	}

	return openWatch(ctx, s, req, &watchSource[unstructured.Unstructured]{
		kind:       st.def.groupKind(),
		apiVersion: st.def.apiVersion(),
		namespace:  req.Namespace,
		from:       st.watch,
		collect:    st.snapshotLocked,
		bookmark: func(rv string) any {
			return registryBookmark(st, rv, req.Options.SendInitialEvents)
		},
	})
}

// watchTypedKind opens a watch on a typed kind.
func (s *ClusterState) watchTypedKind(ctx context.Context, req *Request) (Watch, error) {
	group, open := s.typedWatch(req.Resource)
	if open == nil || req.Group != group || req.Version != apiVersionV1 {
		return nil, ErrNotWatched
	}

	namespace, ok := s.typedWatchNamespace(req)
	if !ok {
		return nil, ErrNotWatched
	}

	return open(ctx, req, namespace)
}

// typedWatchNamespace is the namespace a typed watch covers, "" for all. It
// is not ok when the kind's handler would answer the request otherwise.
func (s *ClusterState) typedWatchNamespace(req *Request) (string, bool) {
	switch {
	case req.Resource == namespacesSegment:
		// Namespaces are cluster-scoped: a namespace in their path is ignored,
		// and a name makes the request a get.
		return "", req.Name == ""
	case req.Namespace == "":
		// A cluster-wide request lists, whatever name it carries.
		return "", true
	default:
		return req.Namespace, req.Name == "" && s.namespaceExists(req.Namespace)
	}
}

// typedOpen opens a watch on a typed kind in one namespace, or "" for all.
type typedOpen func(ctx context.Context, req *Request, namespace string) (Watch, error)

// typedWatch is the group and watch of a typed kind, or a nil watch for a
// kind with none.
func (s *ClusterState) typedWatch(resource string) (group string, open typedOpen) {
	switch resource {
	case namespacesSegment:
		return "", watchTyped(s, s.wNamespaces, "", kindNamespace,
			func(string) []corev1.Namespace { return s.collectNamespacesLocked() })
	case resourceConfigMaps:
		return "", watchTyped(s, s.wConfigMaps, "", kindConfigMap, s.collectConfigMapsLocked)
	case resourcePods:
		return "", watchTyped(s, s.wPods, "", kindPod, s.collectPodsLocked)
	case resourceSecrets:
		return "", watchTyped(s, s.wSecrets, "", kindSecret, s.collectSecretsLocked)
	case resourceServiceAccounts:
		return "", watchTyped(s, s.wServiceAccounts, "", kindServiceAccount, s.collectServiceAccountsLocked)
	case resourceServices:
		return "", watchTyped(s, s.wServices, "", kindService, s.collectServicesLocked)
	case resourceDeployments:
		return apiGroupApps, watchTyped(s, s.wDeployments, apiGroupApps, hpaTargetKindDeployment, s.collectDeploymentsLocked)
	case resourceEndpoints:
		return "", watchTyped(s, s.wEndpoints, "", kindEndpoints, s.collectEndpointsLocked)
	default:
		return "", nil
	}
}

// watchTyped is the watch of a typed kind served at v1. collect lists its
// objects with s.mu held.
func watchTyped[T any](s *ClusterState, from *broadcaster, group, kind string, collect func(namespace string) []T) typedOpen {
	return func(ctx context.Context, req *Request, namespace string) (Watch, error) {
		return openWatch(ctx, s, req, &watchSource[T]{
			kind:      schema.GroupKind{Group: group, Kind: kind},
			namespace: namespace,
			from:      from,
			collect:   collect,
			bookmark: func(rv string) any {
				apiVersion := schema.GroupVersion{Group: group, Version: apiVersionV1}.String()

				return typedBookmark(apiVersion, kind, rv, req.Options.SendInitialEvents)
			},
		})
	}
}

// watchSource is where the events of a watch come from.
type watchSource[T any] struct {
	kind schema.GroupKind
	// apiVersion, when set, is the served version events carry. The versions of
	// a custom resource share one broadcaster.
	apiVersion string
	namespace  string
	from       *broadcaster
	// collect lists the current objects. Callers hold s.mu.
	collect func(namespace string) []T
	// bookmark is the object of the BOOKMARK event at resourceVersion rv.
	bookmark func(rv string) any
}

// openWatch subscribes to src and takes the snapshot the watch starts from.
//
// The subscription comes before the snapshot, both under one s.mu.RLock. A
// write in flight waits for the RLock and publishes to the subscriber; one
// that completed before is in the snapshot. In any other order, a write
// between the two would reach neither.
func openWatch[T any](ctx context.Context, s *ClusterState, req *Request, src *watchSource[T]) (Watch, error) {
	sel, err := s.selectionFor(req)
	if err != nil {
		return nil, err
	}

	resume := req.resumesWatch()

	s.mu.RLock()
	sub := src.from.subscribe(src.namespace)
	items := src.collect(src.namespace)
	rv := s.clusterRVLocked()
	expired := s.watchExpiredLocked(req, resume)
	s.mu.RUnlock()

	// A watch only reads and stays open as long as the client wants, so the
	// request's write scope stays parked to the end.
	_ = snapshot.Park(ctx)

	ctx, cancel := watchContext(ctx, req.Options.TimeoutSeconds)

	w := &watchStream[T]{
		kind: src.kind, apiVersion: src.apiVersion, clock: s.clock,
		sub: sub, done: ctx.Done(), cancel: cancel,
		view: newWatchView(selectionFilter[T](sel), items), expired: expired,
	}

	// A resuming client already holds the current state, so the replay is
	// skipped. There is no watch cache: events between the client's
	// resourceVersion and now are not backfilled, and a client that needs a
	// guarantee relists.
	if !resume {
		w.replay = items
	}

	if req.Options.AllowWatchBookmarks || req.Options.SendInitialEvents {
		w.bookmark = src.bookmark(rv)
	}

	return w, nil
}

// resumesWatch reports whether a watch resumes from a known resourceVersion
// (anything other than absent or "0"). A WatchList request
// (sendInitialEvents) always replays: kubectl 1.30+ and client-go informers
// use it and wait for the bookmark that ends the replay.
func (r *Request) resumesWatch() bool {
	rv := r.Options.ResourceVersion

	return rv != "" && rv != "0" && !r.Options.SendInitialEvents
}

// watchContext bounds a watch by its timeoutSeconds, which client-go
// reflectors always send: the watch then ends cleanly after that many seconds
// and the client opens it again. Without one the watch lasts as long as ctx.
func watchContext(ctx context.Context, seconds int64) (context.Context, context.CancelFunc) {
	if seconds <= 0 {
		return context.WithCancel(ctx)
	}

	return context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
}

// watchExpiredLocked returns the 410 Expired Status for a resuming watch whose
// resourceVersion is below the watch history (watchFloor), as kube-apiserver
// does for an RV older than its watch cache. Nil when the watch can proceed,
// including for a non-numeric RV. Callers hold s.mu.
func (s *ClusterState) watchExpiredLocked(req *Request, resume bool) *metav1.Status {
	if !resume {
		return nil
	}

	rv, err := strconv.ParseUint(req.Options.ResourceVersion, 10, 64)
	if err != nil || rv >= s.watchFloor {
		return nil
	}

	st := expiredWatchStatus()
	st.Message = fmt.Sprintf("too old resource version: %d (%d)", rv, s.watchFloor)

	return st
}

// typedBookmark builds the minimal object a BOOKMARK watch event carries for a
// typed kind: its apiVersion/kind and the current cluster resourceVersion. When
// initialEvents is set (a WatchList streaming-list request), the object also
// carries the k8s.io/initial-events-end annotation that tells a client-go
// reflector the initial state has been fully replayed; without it modern
// kubectl (rollout status / get -w / wait) blocks forever.
func typedBookmark(apiVersion, kind, rv string, initialEvents bool) *metav1.PartialObjectMetadata {
	bm := &metav1.PartialObjectMetadata{
		TypeMeta:   metav1.TypeMeta{APIVersion: apiVersion, Kind: kind},
		ObjectMeta: metav1.ObjectMeta{ResourceVersion: rv},
	}
	if initialEvents {
		bm.Annotations = map[string]string{metav1.InitialEventsAnnotationKey: initialEventsEnd}
	}

	return bm
}

// initialEventsEnd is the value of the annotation that ends a WatchList replay.
const initialEventsEnd = "true"

// Watch event types per the Kubernetes API contract.
const (
	EventAdded    = "ADDED"
	EventModified = "MODIFIED"
	EventDeleted  = "DELETED"
	// EventError carries a Status object (e.g. 410 Gone) that tells a client-go
	// reflector to relist, used when a slow watcher overflowed its buffer.
	EventError = "ERROR"
	// EventBookmark carries an object holding only the latest resourceVersion, so
	// a client that opted in (allowWatchBookmarks=true) can resume from it after a
	// disconnect without a full relist.
	EventBookmark = "BOOKMARK"
)

// expiredWatchStatus is the 410 Gone a real apiserver sends when a watch has
// fallen too far behind; client-go reacts by relisting.
func expiredWatchStatus() *metav1.Status {
	return &metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
		Status:   metav1.StatusFailure,
		Code:     statusGone,
		Reason:   metav1.StatusReasonExpired,
		Message:  "watch events were dropped for a slow client; relist required",
	}
}

// watchSubscriberBuffer is the per-subscriber channel capacity. Events beyond
// it queue in the subscriber's backlog, so one bulk change (a node pool
// resize) does not outrun a watcher that is still reading.
const watchSubscriberBuffer = 64

// watchWindow bounds the backlog. A watcher this far behind is expired. The
// figure is the maximum capacity of kube-apiserver's watch cache; kube-apiserver
// itself closes a slow watcher as soon as its small channel fills, while
// cloudemu queues up to this bound so bulk changes reach every watcher.
const watchWindow = 100 * 1024

// subscriber is one connected client waiting for events on a single resource
// kind+namespace tuple. Caller closes done to unsubscribe; the publisher
// pushes events toward ch and stops once done is closed.
type subscriber struct {
	namespace string // "" matches every namespace
	ch        chan Event
	done      chan struct{}
	// overflow is signaled (once) when the backlog outgrew watchWindow and was
	// discarded. The watch turns that into a 410 Gone so the client relists
	// rather than running with a silently-divergent cache.
	overflow chan struct{}

	// pumps runs the goroutine that moves the backlog into ch.
	pumps *lifecycle.Group

	// mu guards the fields below. backlog holds, in order, the events ch had no
	// room for; pumping is set while a goroutine is moving them into ch.
	mu      sync.Mutex
	backlog []Event
	pumping bool
	expired bool
}

// push queues ev for the subscriber without ever blocking the publisher.
func (sub *subscriber) push(ev Event) {
	sub.mu.Lock()
	defer sub.mu.Unlock()

	if sub.expired {
		return
	}

	if len(sub.backlog) == 0 {
		select {
		case sub.ch <- ev:
			return
		default:
		}
	}

	if len(sub.backlog) >= watchWindow {
		sub.expired, sub.backlog = true, nil
		sub.overflow <- struct{}{}

		return
	}

	sub.backlog = append(sub.backlog, ev)

	if !sub.pumping {
		sub.pumping = sub.pumps.Start(func(context.Context) { sub.pump() })
	}
}

// pump moves the backlog into ch as the watcher reads, and exits once the
// backlog is empty or the watcher is gone.
func (sub *subscriber) pump() {
	for {
		ev, ok := sub.head()
		if !ok {
			return
		}

		select {
		case sub.ch <- ev:
			sub.pop()
		case <-sub.done:
			sub.dropBacklog()

			return
		}
	}
}

// dropBacklog releases the queued events of a watcher that has gone.
func (sub *subscriber) dropBacklog() {
	sub.mu.Lock()
	defer sub.mu.Unlock()

	sub.backlog, sub.pumping = nil, false
}

// head returns the oldest queued event. Without one it marks the pump stopped.
func (sub *subscriber) head() (Event, bool) {
	sub.mu.Lock()
	defer sub.mu.Unlock()

	if len(sub.backlog) == 0 {
		sub.backlog, sub.pumping = nil, false

		return Event{}, false
	}

	return sub.backlog[0], true
}

// pop drops the event head returned, unless the backlog was since discarded.
func (sub *subscriber) pop() {
	sub.mu.Lock()
	defer sub.mu.Unlock()

	if len(sub.backlog) > 0 {
		// Release the object before the slice is reallocated.
		sub.backlog[0] = Event{}
		sub.backlog = sub.backlog[1:]
	}
}

// broadcaster fans out resource mutations to every connected Watch
// subscriber for a given resource kind. One broadcaster per kind (Pods,
// Services, etc.) is owned by ClusterState.
//
// publish never blocks the caller: a slow subscriber queues up to watchWindow
// events and is then expired, without stalling the others or the mutating
// handler.
type broadcaster struct {
	mu   sync.Mutex
	subs []*subscriber
	// observe, when set, sees every event before the subscribers do.
	observe func(eventType string, obj any)
}

func newBroadcaster() *broadcaster {
	return &broadcaster{}
}

// subscribe registers a fresh subscriber for the given namespace ("" =
// across all namespaces) and returns it. Caller must close sub.done to
// unsubscribe; broadcaster won't reference the channel after that.
func (b *broadcaster) subscribe(namespace string) *subscriber {
	sub := &subscriber{
		namespace: namespace,
		ch:        make(chan Event, watchSubscriberBuffer),
		done:      make(chan struct{}),
		overflow:  make(chan struct{}, 1),
		pumps:     lifecycle.NewGroup(),
	}

	b.mu.Lock()
	b.subs = append(b.subs, sub)
	b.mu.Unlock()

	return sub
}

// publish hands off an event to every subscriber whose namespace filter
// matches. Subscribers that have closed their done channel are pruned in
// the same pass.
func (b *broadcaster) publish(eventType, namespace string, obj any) {
	if b.observe != nil {
		b.observe(eventType, obj)
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	keep := b.subs[:0]

	for _, sub := range b.subs {
		select {
		case <-sub.done:
			// Subscriber unsubscribed; drop without warning.
			continue
		default:
		}

		if sub.namespace != "" && sub.namespace != namespace {
			keep = append(keep, sub)

			continue
		}

		sub.push(Event{Type: eventType, Object: obj})

		keep = append(keep, sub)
	}

	clear(b.subs[len(keep):])
	b.subs = keep
}

// watchStream is the Watch of a kind whose objects are published as T.
type watchStream[T any] struct {
	kind       schema.GroupKind
	apiVersion string
	clock      config.Clock

	sub *subscriber
	// done closes when the watch's context ends; cancel releases it.
	done   <-chan struct{}
	cancel context.CancelFunc
	view   watchView[T]

	// replay holds the objects of the snapshot still to be sent.
	replay []T
	// bookmark, when set, is sent once after the replay, so the client learns
	// the resourceVersion to resume from.
	bookmark any
	// expired, when set, is the only event of the watch: the requested
	// resourceVersion is older than the watch history.
	expired *metav1.Status
	ended   bool
}

func (w *watchStream[T]) Kind() schema.GroupKind { return w.kind }

// Close lets the broadcaster drop the subscriber on its next publish.
func (w *watchStream[T]) Close() {
	w.cancel()
	close(w.sub.done)
	_ = w.sub.pumps.Close()
}

func (w *watchStream[T]) Next() (Event, bool) {
	ev, ok := w.next()
	ev.At = w.clock.Now()

	return ev, ok
}

func (w *watchStream[T]) next() (Event, bool) {
	if w.ended {
		return Event{}, false
	}

	if w.expired != nil {
		return w.fail(w.expired), true
	}

	for len(w.replay) > 0 {
		item := w.replay[0]
		w.replay = w.replay[1:]

		if w.view.keep == nil || w.view.keep(item) {
			return Event{Type: EventAdded, Object: item}, true
		}
	}

	if bookmark := w.bookmark; bookmark != nil {
		w.bookmark = nil

		return Event{Type: EventBookmark, Object: bookmark}, true
	}

	return w.live()
}

// live waits for the next change the client's selection covers.
func (w *watchStream[T]) live() (Event, bool) {
	for {
		select {
		case <-w.done:
			return Event{}, false
		case <-w.sub.overflow:
			// This slow watcher fell out of the window and lost events. The 410
			// Gone (Expired) makes client-go relist rather than run with a stale
			// cache, as a real apiserver does.
			return w.fail(expiredWatchStatus()), true
		case ev := <-w.sub.ch:
			if seen, ok := w.view.apply(ev); ok {
				return atVersion(seen, w.apiVersion), true
			}
		}
	}
}

// fail ends the watch with an ERROR event.
func (w *watchStream[T]) fail(st *metav1.Status) Event {
	w.ended = true

	return Event{Type: EventError, Object: st}
}

// watchView tracks the last matching state of each object a selective watcher
// holds, so a change that moves an object across the selector boundary is
// reported as the watcher sees it.
type watchView[T any] struct {
	keep func(T) bool
	held map[string]T
}

// newWatchView seeds the view from the current snapshot. No history is kept,
// so a resumed watch misses transitions that happened between its
// resourceVersion and the subscribe.
func newWatchView[T any](keep func(T) bool, initial []T) watchView[T] {
	v := watchView[T]{keep: keep, held: map[string]T{}}

	for i := range initial {
		if key, ok := objectKey(&initial[i]); ok && keep != nil && keep(initial[i]) {
			v.held[key] = initial[i]
		}
	}

	return v
}

// apply rewrites ev for this watcher, returning false when it must not be sent.
// Streamed objects are published as the same concrete type as initial; a type
// mismatch (never expected) passes through rather than silently dropping.
func (v *watchView[T]) apply(ev Event) (Event, bool) {
	obj, typed := ev.Object.(T)
	if !typed || v.keep == nil {
		return ev, true
	}

	key, _ := objectKey(&obj)
	old, held := v.held[key]
	match := v.keep(obj)

	switch {
	case ev.Type == EventDeleted:
		delete(v.held, key)

		return ev, held || match
	case match:
		v.held[key] = obj

		if !held && ev.Type == EventModified {
			ev.Type = EventAdded
		}

		return ev, true
	case held:
		delete(v.held, key)

		return leftSelection(&old, &obj), true
	default:
		return ev, false
	}
}

// leftSelection is the DELETED event for an object that stopped matching. As a
// real apiserver does, it carries the last matching state at the resourceVersion
// of the change. old is copied first: published objects are shared by watchers.
func leftSelection[T any](old, cur *T) Event {
	ev := Event{Type: EventDeleted, Object: *old}

	src, ok := any(old).(runtime.Object)
	if !ok {
		return ev
	}

	out, ok := any(src.DeepCopyObject()).(*T)
	now, meta := any(cur).(metav1.Object)

	if !ok || !meta {
		return ev
	}

	if obj, isObj := any(out).(metav1.Object); isObj {
		obj.SetResourceVersion(now.GetResourceVersion())
	}

	ev.Object = *out

	return ev
}

// atVersion is ev with its object at apiVersion, when that is set.
func atVersion(ev Event, apiVersion string) Event {
	if apiVersion == "" {
		return ev
	}

	if obj, ok := ev.Object.(unstructured.Unstructured); ok {
		out := obj.DeepCopy()
		out.SetAPIVersion(apiVersion)
		ev.Object = out
	}

	return ev
}
