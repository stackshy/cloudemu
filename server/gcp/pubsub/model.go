package pubsub

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// snapState captures a subscription's ack cursor for later seek/replay.
type snapState struct {
	topic      string // scope.Key of the snapshotted topic
	acked      map[int]bool
	labels     map[string]string
	createTime time.Time
	expireTime time.Time
	iam        *iamPolicy
}

// Backend is the Pub/Sub provider the handler serves.
type Backend interface {
	mqdriver.PubSubTopics
	mqdriver.PubSubTopicLogs
	mqdriver.PubSubSchemas
	mqdriver.PubSubSubscriptions
	mqdriver.PubSubDeliveries
	mqdriver.PubSubCursors

	Clock() config.Clock
}

// Handler serves Pub/Sub v1 REST requests. The provider holds the topics, their
// message logs, the schemas and the subscriptions; the snapshots live here.
type Handler struct {
	ps Backend

	// defaultProject owns requests and cross-service publishes that name no
	// project. The snapshots are keyed by scope.Key(project, name).
	defaultProject string

	mu        sync.RWMutex
	snapshots map[string]*snapState

	// pushDeliverer POSTs the push envelope to a push subscription's endpoint on
	// publish; defaulted to a real-HTTP deliverer so push works in production.
	// functionInvoker invokes any Cloud Function whose eventTrigger targets the
	// topic; nil until the server wires the Cloud Functions handler in.
	pushDeliverer   PushDeliverer
	functionInvoker FunctionInvoker
	// triggers receives the messages of Eventarc's subscriptions, which wait
	// in triggerQueue for one of triggerWorkers.
	triggers       TriggerDeliverer
	triggerQueue   []triggerJob
	triggerWorkers int
	// triggerGen changes when the state is replaced or the handler closes, so
	// deliveries of the old state are dropped; triggerCancel aborts them.
	triggerGen    uint64
	triggerCtx    context.Context //nolint:containedctx // cancels the background deliveries
	triggerCancel context.CancelFunc
	closed        bool
	// retryTimer wakes the earliest pending trigger retry at retryAt.
	retryTimer *time.Timer
	retryAt    time.Time
}

// New returns a Pub/Sub handler backed by ps. defaultProject owns calls that
// name no project.
//
// When ps is the provider Pub/Sub mock, the handler attaches to it so the
// provider snapshot carries the native state held here.
func New(ps Backend, defaultProject string) *Handler {
	h := &Handler{
		ps:             ps,
		defaultProject: defaultProject,
		snapshots:      make(map[string]*snapState),
		pushDeliverer:  newHTTPPushDeliverer(),
	}

	if a, ok := ps.(wireAttacher); ok {
		// Attach fails only on a corrupt pending snapshot; the handler then
		// starts empty, the same as before persistence covered it, and the
		// failure is logged so the lost state is visible.
		if err := a.AttachWireState(h); err != nil {
			log.Printf("pubsub: restoring persisted wire state failed, starting empty: %v", err)
		}
	}

	return h
}

func (h *Handler) now() time.Time { return h.ps.Clock().Now().UTC() }

// keyFor is the store key of name in project, or in the default project when
// project is empty.
func (h *Handler) keyFor(project, name string) string {
	if project == "" {
		project = h.defaultProject
	}

	return scope.Key(project, name)
}

// key is the store key of name in the project the request addressed.
func (h *Handler) key(r *http.Request, name string) string {
	return h.keyFor(scope.ProjectOr(r.Context(), h.defaultProject), name)
}

// resourceRef splits a resource reference. A full name such as
// "projects/{p}/topics/{t}" resolves in its own project, which is how a
// subscription reaches a topic in another project; a short name resolves in
// project.
func (h *Handler) resourceRef(project, ref string) (refProject, name string) {
	if p := scope.FromPath(ref); p != "" {
		project = p
	}

	if project == "" {
		project = h.defaultProject
	}

	return project, shortName(ref)
}
