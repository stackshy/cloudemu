package pubsub

import (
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

	// The Eventarc and Cloud Functions handlers receive messages.
	SetTriggerDeliverer(d TriggerDeliverer)
	SetFunctionInvoker(f FunctionInvoker)
}

// Handler serves Pub/Sub v1 REST requests. The provider holds the topics, their
// message logs, the schemas, the subscriptions and the snapshots.
type Handler struct {
	ps Backend

	// defaultProject owns requests and cross-service publishes that name no
	// project.
	defaultProject string
}

// New returns a Pub/Sub handler backed by ps. defaultProject owns calls that
// name no project.
func New(ps Backend, defaultProject string) *Handler {
	return &Handler{ps: ps, defaultProject: defaultProject}
}
