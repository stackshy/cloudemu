package cloudrun

import (
	"context"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// resourceRef addresses a job, execution, service or revision. An empty project
// or location was left out by the caller.
type resourceRef struct {
	project, location, id string
}

// parseRef reads a bare id or a projects/{p}/locations/{l}/.../{id} name. A
// name that carries its own scope wins over the given project and location.
func parseRef(name, project, location string) resourceRef {
	const projectAt, locationAt, minParts = 1, 3, 5

	parts := strings.Split(name, "/")
	if len(parts) > minParts && parts[0] == projectsSegment && parts[2] == locationsSegment {
		project, location = parts[projectAt], parts[locationAt]
	}

	return resourceRef{project: project, location: location, id: parts[len(parts)-1]}
}

// key is the store key of a resource: its ids are unique per project and
// location, as real Cloud Run resource names are.
func (r resourceRef) key() string { return r.project + "/" + r.location + "/" + r.id }

// newRef is parseRef for a resource about to be created: a missing project is
// the caller's and a missing location is the default region.
func (m *Mock) newRef(ctx context.Context, name, project, location string) resourceRef {
	ref := parseRef(name, project, location)
	if ref.project == "" {
		ref.project = projectctx.ProjectOr(ctx, m.opts.ProjectID)
	}

	ref.location = regionOrDefault(ref.location)

	return ref
}

// addresses reports whether r, whose project and location may be empty, names
// the resource at.
func (r resourceRef) addresses(at resourceRef) bool {
	return at.id == r.id && (r.project == "" || at.project == r.project) &&
		(r.location == "" || at.location == r.location)
}

// bareIDRank orders the resources a bare id matches: the default project counts
// more than the default region.
func (m *Mock) bareIDRank(at resourceRef) int {
	const projectRank, regionRank = 2, 1

	rank := 0
	if at.project == m.opts.ProjectID {
		rank += projectRank
	}

	if at.location == regionOrDefault("") {
		rank += regionRank
	}

	return rank
}

// resolve finds the key among keys that ref addresses, or the key a new
// resource of that name would get when there is none. A full name matches
// exactly. A bare id, from the Go API or a request that names no region,
// matches within the context's project when it carries one. Among several it
// prefers the default project, then the default region, then the first by name.
func (m *Mock) resolve(ctx context.Context, keys []string, ref resourceRef) string {
	if ref.project == "" {
		ref.project, _ = projectctx.Lookup(ctx)
	}

	if ref.project != "" && ref.location != "" {
		return ref.key()
	}

	slices.Sort(keys)

	best, bestRank := "", -1

	for _, key := range keys {
		at := splitKey(key)
		if !ref.addresses(at) {
			continue
		}

		if rank := m.bareIDRank(at); rank > bestRank {
			best, bestRank = key, rank
		}
	}

	if best == "" {
		return m.newRef(ctx, ref.id, ref.project, ref.location).key()
	}

	return best
}

// find returns the stored resource name addresses (see resolve) and its key.
func find[V any](ctx context.Context, m *Mock, store *memstore.Store[V], name string) (v V, key string, ok bool) {
	key = m.resolve(ctx, store.Keys(), parseRef(name, "", ""))
	v, ok = store.Get(key)

	return v, key, ok
}

func splitKey(key string) resourceRef {
	project, rest, _ := strings.Cut(key, "/")
	location, id, _ := strings.Cut(rest, "/")

	return resourceRef{project: project, location: location, id: id}
}

// The keys of a stored resource, and of the parent an execution or revision
// belongs to.
func jobKey(j *driver.Job) string { return resourceRef{j.Project, j.Location, j.Name}.key() }

func serviceKey(s *driver.Service) string { return resourceRef{s.Project, s.Location, s.Name}.key() }

func executionKey(e *driver.Execution) string {
	return resourceRef{e.Project, e.Location, e.Name}.key()
}

func executionJobKey(e *driver.Execution) string {
	return resourceRef{e.Project, e.Location, e.JobName}.key()
}

func revisionKey(r *driver.Revision) string { return resourceRef{r.Project, r.Location, r.Name}.key() }

func revisionServiceKey(r *driver.Revision) string {
	return resourceRef{r.Project, r.Location, r.Service}.key()
}

const (
	wildcardID         = "-"
	parentKindJobs     = "jobs"
	parentKindServices = "services"
	projectsSegment    = "projects"
	locationsSegment   = "locations"
)

// parentMatchesName reports whether a full child resource name carries a
// parent id matching actualParent. Bare ids carry no parent segment, so they
// match unconditionally.
func parentMatchesName(name, parentKind, actualParent string) bool {
	parent := parseParentSegment(name, parentKind)

	return parent == "" || parent == actualParent
}

// parseParentSegment returns the parent resource id ({job} or {service}) from a
// full child resource name of shape
// projects/{p}/locations/{l}/{parentKind}/{parent}/{childKind}/{id}, or "".
func parseParentSegment(name, parentKind string) string {
	const (
		parentKindAt = 4
		parentIDAt   = 5
		minParts     = 8
	)

	parts := strings.Split(name, "/")
	if len(parts) >= minParts && parts[0] == projectsSegment && parts[2] == locationsSegment && parts[parentKindAt] == parentKind {
		return parts[parentIDAt]
	}

	return ""
}

func segMatches(have, want string) bool {
	return want == "" || want == wildcardID || have == want
}

func parentMatches(child, want resourceRef) bool {
	return segMatches(child.project, want.project) &&
		segMatches(child.location, want.location) &&
		segMatches(child.id, want.id)
}

// listChildren lists copies of the children of the parent want addresses. A "-"
// for the parent id or location lists across that scope; a named parent that
// does not exist is NotFound.
func listChildren[P, C any](
	ctx context.Context, m *Mock, kind string, parents *memstore.Store[*P], want resourceRef,
	children *memstore.Store[*C], parentOf func(*C) string, clone func(*C) *C,
) ([]C, error) {
	if want.id != wildcardID && want.location != wildcardID {
		key := m.resolve(ctx, parents.Keys(), want)
		if !parents.Has(key) {
			return nil, notFound(kind, want.id)
		}

		want = splitKey(key)
	}

	if want.project == "" {
		want.project, _ = projectctx.Lookup(ctx)
	}

	out := make([]C, 0)

	for _, c := range children.SortedValues() {
		if parentMatches(splitKey(parentOf(c)), want) {
			out = append(out, *clone(c))
		}
	}

	return out, nil
}
