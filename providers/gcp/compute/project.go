package compute

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// ProjectTag is the internal tag holding the GCP project that owns an
// instance, disk, image or snapshot. Its "cloudemu:gcp" prefix keeps it out of
// the labels the wire layer emits.
const ProjectTag = "cloudemu:gcp:project"

// project returns the project the request addressed, or the configured
// default project when nothing was stamped.
func (m *Mock) project(ctx context.Context) string {
	return scope.ProjectOr(ctx, m.opts.ProjectID)
}

// SetProjectNumberResolver lets a source reference name its project by number.
func (m *Mock) SetProjectNumberResolver(fn func(number string) (string, bool)) { m.projectID = fn }

func (m *Mock) idOfProject(number string) (string, bool) {
	if number == "" || m.projectID == nil {
		return "", false
	}

	return m.projectID(number)
}

// visible reports whether a record with tags belongs to the project ctx
// addresses. A record with no project tag belongs to the default project.
// scope.AllProjects sees every record.
func (m *Mock) visible(ctx context.Context, tags map[string]string) bool {
	if scope.IsAllProjects(ctx) {
		return true
	}

	return m.ownerOf(tags) == m.project(ctx)
}

// ownerOf returns the project that owns a record with tags. A record with no
// project tag belongs to the default project.
func (m *Mock) ownerOf(tags map[string]string) string {
	if owner := tags[ProjectTag]; owner != "" {
		return owner
	}

	return m.opts.ProjectID
}

// stampProject returns tags with the owning project set, allocating the map
// when tags is nil.
func stampProject(tags map[string]string, project string) map[string]string {
	if tags == nil {
		tags = make(map[string]string, 1)
	}

	tags[ProjectTag] = project

	return tags
}

// describeScoped lists records by id, or, with no ids, every record of the
// project ctx addresses. Ids embed their project, so an explicit id lookup is
// not filtered.
func describeScoped[T any](
	ctx context.Context, m *Mock, store *memstore.Store[*T], ids []string, tags func(*T) map[string]string,
) []T {
	if len(ids) > 0 {
		return describeResources(store, ids)
	}

	all := store.All()
	out := make([]T, 0, len(all))

	for _, v := range all {
		if m.visible(ctx, tags(v)) {
			out = append(out, *v)
		}
	}

	return out
}
