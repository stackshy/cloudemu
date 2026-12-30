package notifications

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// The describe functions of the methods marked //cloudemu:operation. Real ONS
// answers both calls without a work request; CloudEmu records one.

// updateTopicIfMatchOperation records only a move to another compartment.
//
//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) updateTopicIfMatchOperation(
	_ context.Context, cfg driver.TopicConfig, _ string, out *driver.TopicInfo,
) (opdriver.Start, bool) {
	return m.topicWork("CHANGE_TOPIC_COMPARTMENT", ociwork.Updated, out), cfg.Scope.Compartment != ""
}

func (m *Mock) changeOCITopicCompartmentOperation(
	_ context.Context, _, _, _ string, out *driver.TopicInfo,
) (opdriver.Start, bool) {
	return m.topicWork("CHANGE_TOPIC_COMPARTMENT", ociwork.Updated, out), true
}

func (m *Mock) deleteTopicIfMatchOperation(_ context.Context, _, _ string, out *driver.TopicInfo) (opdriver.Start, bool) {
	return m.topicWork("DELETE_TOPIC", ociwork.Deleted, out), true
}

func (m *Mock) topicWork(operation, action string, t *driver.TopicInfo) opdriver.Start {
	return ociwork.Request(m.opts, "notifications", t.Scope.Compartment, operation,
		opdriver.Resource{Type: "onstopic", ID: t.ID, Action: action})
}
