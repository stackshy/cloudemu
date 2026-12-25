package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// serveWatch is the shared body of every typed watch handler: subscribe and
// snapshot under one RLock (the ordering streamWatch's contract requires), then
// stream selector-filtered events. collect runs under the held RLock. apiVersion
// and kind identify the resource so a post-sync BOOKMARK can carry the current
// list-level resourceVersion (client-go WatchList resume insurance).
func serveWatch[T any](
	s *ClusterState, w http.ResponseWriter, r *http.Request,
	b *broadcaster, namespace, apiVersion, kind string, collect func() []T,
) {
	sel, err := s.parseSelection(r)
	if err != nil {
		k8sstatus.WriteBadRequest(w, err.Error())

		return
	}

	initial := watchSendInitialEvents(r)
	resume := watchResume(r) && !initial

	s.mu.RLock()
	sub := b.subscribe(namespace)
	items := collect()
	rv := s.clusterRVLocked()
	expired := s.watchExpiredLocked(r, resume)
	s.mu.RUnlock()

	ctx, cancel := watchContext(r)
	defer cancel()

	streamWatch(ctx, w, sub, items, selectionFilter[T](sel), watchOpts{
		resume:      resume,
		bookmarks:   watchBookmarksEnabled(r) || initial,
		bookmarkObj: typedBookmark(apiVersion, kind, rv, initial),
		table:       newWatchTable(s, r, kind, nil),
		expired:     expired,
	})
}

// serveWatchRoute streams a watch on a collection: a typed kind through its
// broadcaster, a registry-backed kind through its store's. A watch the kind's
// handler would refuse (wrong group or version, missing namespace) is left to
// the engine, which answers the error, and so is any other request.
func (s *ClusterState) serveWatchRoute(w http.ResponseWriter, r *http.Request, route *Route) bool {
	if r.Method != http.MethodGet || r.URL.Query().Get(queryWatch) != watchQueryValue {
		return false
	}

	if s.typedDo(route.Resource) != nil {
		return s.serveTypedWatch(w, r, route)
	}

	st := s.reg.lookup(route)
	if st == nil || route.Name != "" {
		return false
	}

	s.serveRegistryWatch(w, r, st, route.Namespace)

	return true
}

// serveTypedWatch streams a watch on a typed kind through its broadcaster.
func (s *ClusterState) serveTypedWatch(w http.ResponseWriter, r *http.Request, route *Route) bool {
	group, watch := s.typedWatch(route.Resource)
	if watch == nil || route.APIGroup != group || route.APIVersion != apiVersionV1 {
		return false
	}

	namespace, ok := s.typedWatchNamespace(route)
	if !ok {
		return false
	}

	watch(w, r, namespace)

	return true
}

// typedWatchNamespace is the namespace a typed watch covers, "" for all. It
// is not ok when the kind's handler would answer the request otherwise.
func (s *ClusterState) typedWatchNamespace(route *Route) (string, bool) {
	switch {
	case route.Resource == namespacesSegment:
		// Namespaces are cluster-scoped: a namespace in their path is ignored,
		// and a name makes the request a get.
		return "", route.Name == ""
	case route.Namespace == "":
		// A cluster-wide request lists, whatever name it carries.
		return "", true
	default:
		return route.Namespace, route.Name == "" && s.namespaceExists(route.Namespace)
	}
}

// typedWatch is the group and watch of a typed kind, or a nil watch for a
// kind with none.
func (s *ClusterState) typedWatch(resource string) (group string, watch func(http.ResponseWriter, *http.Request, string)) {
	switch resource {
	case namespacesSegment:
		return "", s.watchNamespaces
	case resourceConfigMaps:
		return "", s.watchConfigMaps
	case resourcePods:
		return "", s.watchPods
	case resourceSecrets:
		return "", s.watchSecrets
	case resourceServiceAccounts:
		return "", s.watchServiceAccounts
	case resourceServices:
		return "", s.watchServices
	case resourceDeployments:
		return apiGroupApps, s.watchDeployments
	case resourceEndpoints:
		return "", s.watchEndpoints
	default:
		return "", nil
	}
}

func (s *ClusterState) watchNamespaces(w http.ResponseWriter, r *http.Request, _ string) {
	serveWatch(s, w, r, s.wNamespaces, "", "v1", "Namespace",
		s.collectNamespacesLocked)
}

func (s *ClusterState) watchConfigMaps(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wConfigMaps, namespace, "v1", "ConfigMap",
		func() []corev1.ConfigMap { return s.collectConfigMapsLocked(namespace) })
}

func (s *ClusterState) watchSecrets(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wSecrets, namespace, "v1", "Secret",
		func() []corev1.Secret { return s.collectSecretsLocked(namespace) })
}

func (s *ClusterState) watchServices(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wServices, namespace, "v1", "Service",
		func() []corev1.Service { return s.collectServicesLocked(namespace) })
}

func (s *ClusterState) watchServiceAccounts(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wServiceAccounts, namespace, "v1", "ServiceAccount",
		func() []corev1.ServiceAccount { return s.collectServiceAccountsLocked(namespace) })
}

func (s *ClusterState) watchDeployments(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wDeployments, namespace, apiVersionAppsV1, "Deployment",
		func() []appsv1.Deployment { return s.collectDeploymentsLocked(namespace) })
}

func (s *ClusterState) watchPods(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wPods, namespace, "v1", "Pod",
		func() []corev1.Pod { return s.collectPodsLocked(namespace) })
}

func (s *ClusterState) watchEndpoints(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wEndpoints, namespace, "v1", "Endpoints",
		func() []corev1.Endpoints { return s.collectEndpointsLocked(namespace) })
}

// parseSelection parses a watch's selectors with the apiserver's own
// parsers. The error text is what a real apiserver puts in its 400 response.
func (s *ClusterState) parseSelection(r *http.Request) (selection, error) {
	q := r.URL.Query()

	return s.selectionFor(q.Get("labelSelector"), q.Get("fieldSelector"), parseRoute(r.URL.Path))
}

// watchContext bounds a watch by its timeoutSeconds parameter, which client-go
// reflectors always send: the stream then ends cleanly after that many
// seconds and the client re-establishes it. Without the parameter (or with a
// non-positive or malformed value) the watch lasts as long as the request.
func watchContext(r *http.Request) (context.Context, context.CancelFunc) {
	secs, err := strconv.ParseInt(r.URL.Query().Get("timeoutSeconds"), 10, 64)
	if err != nil || secs <= 0 {
		return context.WithCancel(r.Context())
	}

	return context.WithTimeout(r.Context(), time.Duration(secs)*time.Second)
}

// watchExpiredLocked returns the 410 Expired Status for a resuming watch whose
// resourceVersion is below the watch history (watchFloor), as kube-apiserver
// does for an RV older than its watch cache. Nil when the watch can proceed,
// including for a non-numeric RV. Callers hold s.mu.
func (s *ClusterState) watchExpiredLocked(r *http.Request, resume bool) *metav1.Status {
	if !resume {
		return nil
	}

	rv, err := strconv.ParseUint(r.URL.Query().Get("resourceVersion"), 10, 64)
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
		bm.Annotations = map[string]string{metav1.InitialEventsAnnotationKey: watchQueryValue}
	}

	return bm
}

// watchOpts carries the per-request watch behaviors parsed from the query.
type watchOpts struct {
	apiVersion string
	// resume is true when the client passed resourceVersion>0: it already has
	// the current state, so the initial full-snapshot replay is skipped and only
	// subsequent events are streamed. (There is no watch-cache history, so events
	// strictly between the client's RV and watch establishment are not backfilled;
	// a documented emulation simplification. A client that needs a guarantee
	// relists.)
	resume bool
	// bookmarks is true when the client passed allowWatchBookmarks=true.
	bookmarks bool
	// bookmarkObj, when non-nil and bookmarks is set, is emitted once after the
	// initial sync as a BOOKMARK event carrying the current resourceVersion, so
	// the client can resume from it without a relist. For a WatchList request
	// (sendInitialEvents=true) it also carries the k8s.io/initial-events-end
	// annotation marking the end of the initial-state replay.
	bookmarkObj any
	// table, when non-nil, renders every object event as a one-row Table
	// (`kubectl get -w` asks for Table watch events).
	table *watchTable
	// expired, when non-nil, is sent as the only event (ERROR) before the stream
	// ends: the requested resourceVersion is older than the watch history.
	expired *metav1.Status
}

// watchTable converts watch event objects into meta.k8s.io/v1 Tables the way
// kube-apiserver does for an Accept of as=Table: one row per event, with the
// column definitions sent only on the first event. Status objects (ERROR
// events) pass through untouched. Used by a single streaming goroutine.
type watchTable struct {
	s           *ClusterState
	proj        *tableProjector
	mode        string
	sentHeaders bool
}

// wantsTable reports whether a watch asks for Table rows.
func wantsTable(r *http.Request) bool {
	return wantsTableMedia(r.Header.Get("Accept"))
}

// includeObjectMode is the TableOptions.IncludeObject a watch asked for.
func includeObjectMode(r *http.Request) string {
	return includeObjectModeOf(r.URL.Query().Get("includeObject"), r.Header.Get("Accept"))
}

// newWatchTable returns the Table presenter for a watch request, or nil when
// the client did not ask for Table output.
func newWatchTable(s *ClusterState, r *http.Request, kind string, override *tableProjector) *watchTable {
	if !wantsTable(r) {
		return nil
	}

	return &watchTable{s: s, proj: resolveProjector(kind, override), mode: includeObjectMode(r)}
}

// present returns ev ready for the wire: unchanged without a Table request or
// for an ERROR event, else with its object replaced by a one-row Table.
func (wt *watchTable) present(ev watchEvent) watchEvent {
	if wt == nil || ev.Type == EventError {
		return ev
	}

	u, err := asUnstructured(ev.Object)
	if err != nil {
		return ev
	}

	// The apiserver embeds only metadata for the initial-events-end bookmark.
	mode := wt.mode
	if _, ok := u.GetAnnotations()[metav1.InitialEventsAnnotationKey]; ok {
		mode = includeObjectMetadata
	}

	table := &metav1.Table{
		TypeMeta: metav1.TypeMeta{Kind: "Table", APIVersion: tableAPIVersion},
		ListMeta: metav1.ListMeta{ResourceVersion: u.GetResourceVersion()},
		Rows:     []metav1.TableRow{wt.s.tableRow(u, wt.proj, mode)},
	}

	if !wt.sentHeaders {
		table.ColumnDefinitions = wt.proj.columns
		wt.sentHeaders = true
	}

	return watchEvent{Type: ev.Type, Object: table}
}

// watchResume reports whether the request is resuming from a known
// resourceVersion (anything other than absent or "0").
func watchResume(r *http.Request) bool {
	rv := r.URL.Query().Get("resourceVersion")

	return rv != "" && rv != "0"
}

// watchBookmarksEnabled reports whether the client opted into BOOKMARK events.
func watchBookmarksEnabled(r *http.Request) bool {
	return r.URL.Query().Get("allowWatchBookmarks") == watchQueryValue
}

// watchSendInitialEvents reports whether the request is a WatchList
// streaming-list (`sendInitialEvents=true`): the current state is streamed as
// ADDED events, then a terminal BOOKMARK carrying the initial-events-end
// annotation is emitted. kubectl 1.30+ (rollout status / get -w / wait) and
// modern client-go informers default to this protocol and block until they see
// that annotated bookmark. resourceVersionMatch=NotOlderThan with an empty/"0"
// resourceVersion means "current state then stream", so the initial replay is
// always performed (resume is forced off by the caller).
func watchSendInitialEvents(r *http.Request) bool {
	return r.URL.Query().Get("sendInitialEvents") == watchQueryValue
}

// Watch event types per the Kubernetes API contract. Wire format is
// {"type":"<EventType>","object":{...}} sent as one JSON object per chunk.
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
		Code:     http.StatusGone,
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

// watchEvent is one event on a watch stream. Object holds the published value
// as-is (a typed struct or an unstructured.Unstructured) so selector filters can
// type-assert it; MarshalJSON renders the wire shape.
type watchEvent struct {
	Type   string
	Object any
}

// MarshalJSON renders the kube-apiserver wire shape
// {"type":"<TYPE>","object":{<the resource JSON>}}. Registry kinds publish
// unstructured.Unstructured by value, and its MarshalJSON has a pointer
// receiver, so encoding the bare value emits the Go field instead
// ({"Object":{...}}), which client-go rejects with "Object 'Kind' is missing".
func (ev watchEvent) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Type   string `json:"type"`
		Object any    `json:"object"`
	}{Type: ev.Type, Object: wireObject(ev.Object)})
}

// wireObject returns the value to JSON-encode for a watch event object:
// the content map of an unstructured.Unstructured value, else obj unchanged.
func wireObject(obj any) any {
	if u, ok := obj.(unstructured.Unstructured); ok {
		return u.UnstructuredContent()
	}

	return obj
}

// subscriber is one connected client waiting for events on a single resource
// kind+namespace tuple. Caller closes done to unsubscribe; the publisher
// pushes events toward ch and stops once done is closed.
type subscriber struct {
	namespace string // "" matches every namespace
	ch        chan watchEvent
	done      chan struct{}
	// overflow is signaled (once) when the backlog outgrew watchWindow and was
	// discarded. streamWatch turns that into a 410 Gone so the client relists
	// rather than running with a silently-divergent cache.
	overflow chan struct{}

	// mu guards the fields below. backlog holds, in order, the events ch had no
	// room for; pumping is set while a goroutine is moving them into ch.
	mu      sync.Mutex
	backlog []watchEvent
	pumping bool
	expired bool
}

// push queues ev for the subscriber without ever blocking the publisher.
func (sub *subscriber) push(ev watchEvent) {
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
		sub.pumping = true

		go sub.pump()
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
func (sub *subscriber) head() (watchEvent, bool) {
	sub.mu.Lock()
	defer sub.mu.Unlock()

	if len(sub.backlog) == 0 {
		sub.backlog, sub.pumping = nil, false

		return watchEvent{}, false
	}

	return sub.backlog[0], true
}

// pop drops the event head returned, unless the backlog was since discarded.
func (sub *subscriber) pop() {
	sub.mu.Lock()
	defer sub.mu.Unlock()

	if len(sub.backlog) > 0 {
		// Release the object before the slice is reallocated.
		sub.backlog[0] = watchEvent{}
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
		ch:        make(chan watchEvent, watchSubscriberBuffer),
		done:      make(chan struct{}),
		overflow:  make(chan struct{}, 1),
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

		sub.push(watchEvent{Type: eventType, Object: obj})

		keep = append(keep, sub)
	}

	clear(b.subs[len(keep):])
	b.subs = keep
}

// streamWatch handles ?watch=true requests for a given resource kind. It
// emits an initial ADDED event for every item in initial (so client-go
// Reflectors see the full state), then streams events from sub until the
// client disconnects.
//
// CALLER MUST SUBSCRIBE BEFORE TAKING THE SNAPSHOT, BOTH UNDER THE SAME
// state.mu LOCK. That ordering is what closes the otherwise-present race
// between snapshot-and-subscribe: without it, a mutation landing between
// snapshot-release and subscribe-register would be invisible to the
// subscriber (event published with no subscriber yet, state change not in
// snapshot). The handler pattern is:
//
//	s.mu.RLock()
//	sub := broadcaster.subscribe(namespace)   // visible to subsequent publishers
//	initial := <collect snapshot under RLock>
//	s.mu.RUnlock()
//	streamWatch(r.Context(), w, sub, initial)
//
// Any mutation in flight while we hold RLock waits for RUnlock and then
// publishes; the subscriber picks it up from sub.ch. Any mutation that
// completed before our RLock is already in the snapshot.
//
// streamWatch closes sub.done on return so broadcaster.publish can prune
// the subscriber slice on the next publish.
// keep, when non-nil, filters both the initial snapshot and streamed events to
// the objects a client's labelSelector/fieldSelector matches, and an object
// that moves into or out of the selection is reported as ADDED or DELETED, as
// a real apiserver does. Without it a
// selective watch (`kubectl get pods -l app=x -w`, or any informer built with a
// selector) would receive non-matching objects, polluting reflector caches and
// firing spurious reconciles, which the reconcile engine amplifies.
//
//nolint:gocyclo // snapshot + stream loop with selector filtering; splitting further would hide the subscribe/snapshot ordering contract.
func streamWatch[T any](
	ctx context.Context,
	w http.ResponseWriter,
	sub *subscriber,
	initial []T,
	keep func(T) bool,
	opts watchOpts,
) {
	defer close(sub.done)

	// A watch only reads and stays open as long as the client wants, so the
	// request's write scope stays parked to the end.
	_ = snapshot.Park(ctx)

	flusher, ok := w.(http.Flusher)
	if !ok {
		k8sstatus.WriteStatus(w, http.StatusInternalServerError, metav1.StatusReasonInternalError,
			"k8s api: watch requires a flushable ResponseWriter")

		return
	}

	w.Header().Set("Content-Type", contentTypeJSON)
	w.Header().Set("Transfer-Encoding", "chunked")
	w.WriteHeader(http.StatusOK)
	// Send the headers now, as kube-apiserver does. Otherwise a watch with
	// nothing to replay (a resume, or an empty collection) leaves the client
	// blocked in its request until the first event happens to arrive.
	flusher.Flush()

	enc := json.NewEncoder(w)
	view := newWatchView(keep, initial)

	if opts.expired != nil {
		encodeWatchEvent(enc, flusher, nil, watchEvent{Type: EventError, Object: opts.expired})

		return
	}

	// A resuming watch (resourceVersion>0) already holds the current state, so
	// the full ADDED replay is skipped; only subsequent events are streamed.
	if !opts.resume {
		for _, item := range initial {
			if keep != nil && !keep(item) {
				continue
			}

			if !encodeWatchEvent(enc, flusher, opts.table, watchEvent{Type: EventAdded, Object: item}) {
				return
			}
		}
	}

	// Emit a single post-sync BOOKMARK so an opted-in client learns the current
	// resourceVersion to resume from. Bypasses keep (a bookmark is not a T).
	if opts.bookmarks && opts.bookmarkObj != nil {
		if !encodeWatchEvent(enc, flusher, opts.table, watchEvent{Type: EventBookmark, Object: opts.bookmarkObj}) {
			return
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.overflow:
			// This slow watcher fell out of the window and lost events. Send a 410
			// Gone (Expired) like a real apiserver so the client-go reflector
			// relists rather than running with a permanently-stale cache, then
			// end the stream.
			encodeWatchEvent(enc, flusher, opts.table, watchEvent{Type: EventError, Object: expiredWatchStatus()})

			return
		case ev, ok := <-sub.ch:
			if !ok {
				return
			}

			ev, ok = view.apply(ev)
			if !ok {
				continue
			}

			ev = presentWatchEvent(ev, opts.apiVersion)

			if !encodeWatchEvent(enc, flusher, opts.table, ev) {
				return
			}
		}
	}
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
func (v *watchView[T]) apply(ev watchEvent) (watchEvent, bool) {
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
func leftSelection[T any](old, cur *T) watchEvent {
	ev := watchEvent{Type: EventDeleted, Object: *old}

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

func presentWatchEvent(ev watchEvent, apiVersion string) watchEvent {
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

// encodeWatchEvent writes one watch event (as a Table when table is set) and
// flushes it, returning false if the write failed (client gone) so the caller
// stops streaming. json.Encoder ends each event with a newline, the framing the
// apiserver's JSON watch stream uses.
func encodeWatchEvent(enc *json.Encoder, flusher http.Flusher, table *watchTable, ev watchEvent) bool {
	if err := enc.Encode(table.present(ev)); err != nil {
		return false
	}

	flusher.Flush()

	return true
}

// serveRegistryWatch streams a watch on a registry-backed kind, in one
// namespace or ("" ) across all of them.
func (s *ClusterState) serveRegistryWatch(w http.ResponseWriter, r *http.Request, st *registryStore, namespace string) {
	if st.def.namespaced && namespace != "" && !s.namespaceExists(namespace) {
		k8sstatus.WriteNotFound(w, "k8s api: namespace not found: "+namespace)

		return
	}

	sel, err := s.parseSelection(r)
	if err != nil {
		k8sstatus.WriteBadRequest(w, err.Error())

		return
	}

	initial := watchSendInitialEvents(r)
	resume := watchResume(r) && !initial

	s.mu.RLock()
	sub := st.watch.subscribe(namespace)
	items := st.snapshotLocked(namespace)
	rv := s.clusterRVLocked()
	expired := s.watchExpiredLocked(r, resume)
	s.mu.RUnlock()

	ctx, cancel := watchContext(r)
	defer cancel()

	streamWatch(ctx, w, sub, items, selectionFilter[unstructured.Unstructured](sel), watchOpts{
		apiVersion:  st.def.apiVersion(),
		resume:      resume,
		expired:     expired,
		bookmarks:   watchBookmarksEnabled(r) || initial,
		bookmarkObj: registryBookmark(st, rv, initial),
		table:       newWatchTable(s, r, st.def.kind, st.def.tableColumns),
	})
}
