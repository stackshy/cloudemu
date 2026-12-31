package pubsub

import (
	"context"
	"maps"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the topics, subscriptions, snapshots and schemas of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.subs.mu.Lock()
	maps.DeleteFunc(m.subs.byKey, func(key string, _ *subscriptionState) bool { return containers.InProject(key, in.Project) })
	maps.DeleteFunc(m.subs.snapshots, func(key string, _ *snapshotState) bool { return containers.InProject(key, in.Project) })
	m.subs.mu.Unlock()

	// A subscription of another project keeps its deleted topic.
	for _, url := range m.queues.Keys() {
		if containers.InProject(url, in.Project) {
			m.deleteQueue(url)
		}
	}

	m.logs.mu.Lock()
	maps.DeleteFunc(m.logs.logs, func(key string, _ *topicLog) bool { return containers.InProject(key, in.Project) })
	m.logs.mu.Unlock()

	containers.DeleteProjectKeys(in.Project, m.schemas)

	return nil
}
