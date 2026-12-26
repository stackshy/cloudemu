package pubsub

import (
	"context"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// Backend is the Pub/Sub provider the handler serves.
type Backend interface {
	mqdriver.PubSubTopics
	mqdriver.PubSubTopicLogs
	mqdriver.PubSubSchemas
	mqdriver.PubSubSubscriptions
	mqdriver.PubSubDeliveries
	mqdriver.PubSubCursors
	mqdriver.PubSubSnapshots

	Clock() config.Clock
	// SetDeliverer sets what delivers the messages the provider adds itself.
	SetDeliverer(d interface {
		DropDeliveries()
		DeliverAdded(ctx context.Context, project, topic string, added *mqdriver.PubSubTopicLog)
	})
}

// Handler serves Pub/Sub v1 REST requests. The provider holds the topics, their
// message logs, the schemas, the subscriptions and the snapshots.
type Handler struct {
	ps Backend

	// defaultProject owns requests and cross-service publishes that name no
	// project.
	defaultProject string

	mu sync.Mutex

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
// name no project. The handler also delivers the messages ps adds itself.
func New(ps Backend, defaultProject string) *Handler {
	h := &Handler{
		ps:             ps,
		defaultProject: defaultProject,
		pushDeliverer:  newHTTPPushDeliverer(),
	}

	ps.SetDeliverer(h)

	return h
}

func (h *Handler) now() time.Time { return h.ps.Clock().Now().UTC() }
