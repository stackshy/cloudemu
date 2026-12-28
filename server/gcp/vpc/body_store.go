package vpc

import (
	"context"
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// kindRouter and kindRoute name the resources in error messages.
const (
	kindRouter = "router"
	kindRoute  = "route"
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

// checkFree returns nil when name is not taken, AlreadyExists when it is, and
// the lookup's own error when that failed.
func (s bodyStore) checkFree(ctx context.Context, project, scope, name, kind string) error {
	_, err := s.get(ctx, project, scope, name)
	if err == nil {
		return cerrors.Newf(cerrors.AlreadyExists, "%s %s already exists", kind, name)
	}

	if cerrors.IsNotFound(err) {
		return nil
	}

	return err
}

// writeLookupError answers a failed get: a missing resource by its kind and
// name, and any other failure with its own error.
func writeLookupError(w http.ResponseWriter, err error, kind, name string) {
	if cerrors.IsNotFound(err) {
		err = cerrors.Newf(cerrors.NotFound, "%s %s not found", kind, name)
	}

	writeNetError(w, err)
}

func (s bodyStore) put(ctx context.Context, project, scope, name string, body json.RawMessage) error {
	if s.store == nil {
		return errNetResourcesUnsupported
	}

	return s.store.PutGCPNetResource(ctx, s.key(project, scope, name), body)
}

func (s bodyStore) get(ctx context.Context, project, scope, name string) (json.RawMessage, error) {
	if s.store == nil {
		return nil, errNetResourcesUnsupported
	}

	r, err := s.store.GetGCPNetResource(ctx, s.key(project, scope, name))
	if err != nil {
		return nil, err
	}

	return r.Body, nil
}

// list returns a project's bodies in scope, or in every scope when empty.
func (s bodyStore) list(ctx context.Context, project, scope string) ([]json.RawMessage, error) {
	if s.store == nil {
		return nil, nil
	}

	all, err := s.store.ListGCPNetResources(ctx, s.collection, project, scope)
	if err != nil {
		return nil, err
	}

	out := make([]json.RawMessage, 0, len(all))
	for i := range all {
		out = append(out, all[i].Body)
	}

	return out, nil
}

func (s bodyStore) delete(ctx context.Context, project, scope, name string) error {
	if s.store == nil {
		return errNetResourcesUnsupported
	}

	return s.store.DeleteGCPNetResource(ctx, s.key(project, scope, name))
}
