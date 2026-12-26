package vpc

import (
	"context"
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// errNetResourcesUnsupported is returned when the networking driver does not
// implement the GCP resource capability.
var errNetResourcesUnsupported = cerrors.New(cerrors.Unimplemented,
	"this compute collection is not supported by this networking driver")

// bodyStore keeps one collection of verbatim REST bodies (routers, routes) in
// the provider, so they are part of its snapshot and other resources can be
// checked against them.
type bodyStore struct {
	store      netdriver.GCPNetResourceStore
	collection string
}

func newBodyStore(n netdriver.Networking, collection string) bodyStore {
	s, _ := netdriver.NetworkingAs[netdriver.GCPNetResourceStore](n)

	return bodyStore{store: s, collection: collection}
}

func (s bodyStore) key(project, scope, name string) netdriver.GCPNetKey {
	return netdriver.GCPNetKey{Collection: s.collection, Project: project, Scope: scope, Name: name}
}

func (s bodyStore) put(ctx context.Context, project, scope, name string, body json.RawMessage) error {
	if s.store == nil {
		return errNetResourcesUnsupported
	}

	return s.store.PutGCPNetResource(ctx, s.key(project, scope, name), body)
}

func (s bodyStore) get(project, scope, name string) (json.RawMessage, bool) {
	if s.store == nil {
		return nil, false
	}

	r, err := s.store.GetGCPNetResource(context.Background(), s.key(project, scope, name))
	if err != nil {
		return nil, false
	}

	return r.Body, true
}

// list returns a project's bodies in scope, or in every scope when empty.
func (s bodyStore) list(project, scope string) []json.RawMessage {
	if s.store == nil {
		return nil
	}

	all, err := s.store.ListGCPNetResources(context.Background(), s.collection, project, scope)
	if err != nil {
		return nil
	}

	out := make([]json.RawMessage, 0, len(all))
	for i := range all {
		out = append(out, all[i].Body)
	}

	return out
}

func (s bodyStore) delete(ctx context.Context, project, scope, name string) error {
	if s.store == nil {
		return errNetResourcesUnsupported
	}

	return s.store.DeleteGCPNetResource(ctx, s.key(project, scope, name))
}
