package gcp

import (
	"context"
	"net/http"
	"slices"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/services/scope"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// scopeResolver reads the project of a request. The handlers still put it in the
// request context themselves, each for the paths it serves.
type scopeResolver struct {
	buckets storagedriver.GCSBucketOwner // nil without Cloud Storage
}

func newScopeResolver(d *Drivers) scopeResolver {
	buckets, _ := d.Storage.(storagedriver.GCSBucketOwner)

	return scopeResolver{buckets: buckets}
}

// Resolve implements server.ScopeResolver.
func (s scopeResolver) Resolve(r *http.Request, c *server.Call) (context.Context, scope.Request, error) {
	c.Resource = r.URL.Path

	req, _ := scope.FromContext(r.Context())

	if call, ok := server.GRPCCallOf(r); ok {
		c.Resource, c.Operation = call.Resource, call.Method
		req.Project = scope.FromPath(call.Resource)
	} else {
		req.Project = s.projectOf(r)
	}

	return r.Context(), req, nil
}

// projectOf returns the project the request acts in: the one in its path, the
// one a bucket is created or listed in, or the owner of the bucket it names.
func (s scopeResolver) projectOf(r *http.Request) string {
	segs := pathSegments(r.URL.Path)
	if project, ok := pathProject(segs); ok {
		return project
	}

	// The batch endpoint names no project and no bucket. Each of its calls is
	// a request with a scope of its own.
	if r.URL.Path == computeBatchPath {
		return ""
	}

	return s.bucketProject(r, segs)
}

func (s scopeResolver) bucketProject(r *http.Request, segs []string) string {
	if s.buckets == nil {
		return ""
	}

	i := slices.Index(segs, "b")
	if i < 1 || !isAPIVersion(segs[i-1]) { // the XML API: /{bucket}/{object}
		return s.ownerOf(r.Context(), segs[0])
	}

	if i+1 == len(segs) {
		return r.URL.Query().Get("project")
	}

	return s.ownerOf(r.Context(), segs[i+1])
}

func (s scopeResolver) ownerOf(ctx context.Context, bucket string) string {
	project, err := s.buckets.BucketProject(ctx, bucket)
	if err != nil {
		return ""
	}

	return project
}
