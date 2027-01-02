package gcs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// ACL scopes and modes understood by the backing storagedriver.GCSACLs.
const (
	aclScopeBucket        = "bucket"
	aclScopeDefaultObject = "defaultObject"
	aclScopeObject        = "object"

	aclModeInsert = "insert"
	aclModeUpdate = "update"
	aclModePatch  = "patch"

	subresACL              = "acl"
	subresDefaultObjectACL = "defaultObjectAcl"

	projectionFull = "full"

	// pathACLEntity is /b/{bucket}/{acl|defaultObjectAcl}/{entity} = 4 segments.
	pathACLEntity = 4
	// rawObjectACLWithEntity is the segment count of {object}/acl/{entity}.
	rawObjectACLWithEntity = 3
	// rawObjectACLCollection is the segment count of {object}/acl.
	rawObjectACLCollection = 2
)

// aclResource is a storage#bucketAccessControl / storage#objectAccessControl.
type aclResource struct {
	Kind        string          `json:"kind,omitempty"`
	ID          string          `json:"id,omitempty"`
	SelfLink    string          `json:"selfLink,omitempty"`
	Bucket      string          `json:"bucket,omitempty"`
	Object      string          `json:"object,omitempty"`
	Generation  string          `json:"generation,omitempty"`
	Entity      string          `json:"entity"`
	Role        string          `json:"role"`
	Email       string          `json:"email,omitempty"`
	Domain      string          `json:"domain,omitempty"`
	ProjectTeam json.RawMessage `json:"projectTeam,omitempty"`
	Etag        string          `json:"etag,omitempty"`
}

type aclListResponse struct {
	Kind  string        `json:"kind"`
	Items []aclResource `json:"items"`
}

// aclTarget names the ACL a request addresses. A zero generation is the live
// object.
type aclTarget struct {
	bucket, scope, object string
	generation            int64
}

func (t aclTarget) kind() string {
	if t.scope == aclScopeBucket {
		return "storage#bucketAccessControl"
	}

	return "storage#objectAccessControl"
}

// stamp fills the server-computed fields of an entry read from the store.
func (h *Handler) stamp(r *http.Request, t aclTarget, e *aclResource) {
	e.Kind = t.kind()
	e.Bucket = t.bucket

	base := "/storage/v1/b/" + t.bucket

	switch t.scope {
	case aclScopeBucket:
		e.ID = t.bucket + "/" + e.Entity
		e.SelfLink = selfLink(r, base+"/acl/"+e.Entity)
	case aclScopeDefaultObject:
		e.ID = t.bucket + "/" + e.Entity
		e.SelfLink = selfLink(r, base+"/defaultObjectAcl/"+e.Entity)
	default:
		gen := h.aclGeneration(r, t)

		e.Object = t.object
		e.Generation = gen
		e.ID = t.bucket + "/" + t.object + "/" + gen + "/" + e.Entity
		e.SelfLink = selfLink(r, base+"/o/"+url.PathEscape(t.object)+"/acl/"+e.Entity)
	}
}

// aclGeneration returns the object generation an ACL entry reports.
func (h *Handler) aclGeneration(r *http.Request, t aclTarget) string {
	if t.generation != 0 {
		return strconv.FormatInt(t.generation, 10)
	}

	if info, err := h.bucket.HeadObject(r.Context(), t.bucket, t.object); err == nil && info.Generation > 0 {
		return strconv.FormatInt(info.Generation, 10)
	}

	return "1"
}

func (h *Handler) decodeACL(raw []byte, r *http.Request, t aclTarget) (aclResource, error) {
	var e aclResource
	if err := json.Unmarshal(raw, &e); err != nil {
		return e, err
	}

	h.stamp(r, t, &e)

	return e, nil
}

// aclCollection serves GET (list) and POST (insert) on an ACL collection.
func (h *Handler) aclCollection(w http.ResponseWriter, r *http.Request, t aclTarget) {
	if h.acl == nil {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "ACLs not supported"))
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.listACL(w, r, t)
	case http.MethodPost:
		h.writeACLEntry(w, r, t, "", aclModeInsert)
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// aclEntity serves GET, PUT, PATCH and DELETE on one ACL entry.
func (h *Handler) aclEntity(w http.ResponseWriter, r *http.Request, t aclTarget, entity string) {
	if h.acl == nil {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "ACLs not supported"))
		return
	}

	switch r.Method {
	case http.MethodGet:
		var (
			raw []byte
			err error
		)

		if t.generation != 0 {
			raw, err = h.acl.GetObjectACLGCS(r.Context(), t.bucket, t.object, entity, t.generation)
		} else {
			raw, err = h.acl.GetACLGCS(r.Context(), t.bucket, t.scope, t.object, entity)
		}

		if err != nil {
			writeErr(w, err)
			return
		}

		h.writeACLRaw(w, r, t, raw)
	case http.MethodPut:
		h.writeACLEntry(w, r, t, entity, aclModeUpdate)
	case http.MethodPatch:
		h.writeACLEntry(w, r, t, entity, aclModePatch)
	case http.MethodDelete:
		var err error

		if t.generation != 0 {
			err = h.acl.DeleteObjectACLGCS(r.Context(), t.bucket, t.object, entity, t.generation)
		} else {
			err = h.acl.DeleteACLGCS(r.Context(), t.bucket, t.scope, t.object, entity)
		}

		if err != nil {
			writeErr(w, err)
			return
		}

		w.WriteHeader(http.StatusNoContent)
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) writeACLRaw(w http.ResponseWriter, r *http.Request, t aclTarget, raw []byte) {
	e, err := h.decodeACL(raw, r, t)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.Internal, err.Error()))
		return
	}

	writeJSON(w, http.StatusOK, e)
}

func (h *Handler) listACL(w http.ResponseWriter, r *http.Request, t aclTarget) {
	var (
		raw []byte
		err error
	)

	if t.generation != 0 {
		raw, err = h.acl.ListObjectACLGCS(r.Context(), t.bucket, t.object, t.generation)
	} else {
		raw, err = h.acl.ListACLGCS(r.Context(), t.bucket, t.scope, t.object)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	items, err := h.decodeACLList(raw, r, t)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.Internal, err.Error()))
		return
	}

	kind := "storage#objectAccessControls"
	if t.scope == aclScopeBucket {
		kind = "storage#bucketAccessControls"
	}

	writeJSON(w, http.StatusOK, aclListResponse{Kind: kind, Items: items})
}

func (h *Handler) decodeACLList(raw []byte, r *http.Request, t aclTarget) ([]aclResource, error) {
	var items []aclResource
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}

	for i := range items {
		h.stamp(r, t, &items[i])
	}

	return items, nil
}

// writeACLEntry reads the request body and inserts, updates or patches an entry.
// pathEntity is the entity from the URL (empty for insert, where it comes from
// the body).
func (h *Handler) writeACLEntry(w http.ResponseWriter, r *http.Request, t aclTarget, pathEntity, mode string) {
	var body aclResource
	if !decodeJSON(w, r, &body) {
		return
	}

	if pathEntity != "" {
		body.Entity = pathEntity
	}

	in, err := json.Marshal(body)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, err.Error()))
		return
	}

	var raw []byte

	if t.generation != 0 {
		raw, err = h.acl.SetObjectACLGCS(r.Context(), t.bucket, t.object, mode, t.generation, in)
	} else {
		raw, err = h.acl.SetACLGCS(r.Context(), t.bucket, t.scope, t.object, mode, in)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	h.writeACLRaw(w, r, t, raw)
}

// applyACLRequest applies the predefined ACL named by predefined and/or the
// explicit entries to one scope. A predefined value wins over explicit entries,
// as in real GCS where supplying both is rejected only by the clients.
func (h *Handler) applyACLRequest(ctx context.Context, t aclTarget, predefined string, entries []aclResource) error {
	if h.acl == nil {
		return nil
	}

	if len(entries) > 0 {
		raw, err := json.Marshal(entries)
		if err != nil {
			return err
		}

		if rerr := h.acl.ReplaceACLGCS(ctx, t.bucket, t.scope, t.object, raw); rerr != nil {
			return rerr
		}
	}

	if predefined != "" {
		return h.acl.ApplyPredefinedACLGCS(ctx, t.bucket, t.scope, t.object, predefined)
	}

	return nil
}

// checkDestinationACL rejects a bad destinationPredefinedAcl before copy,
// rewrite or compose writes anything, so a 400 never leaves an object behind.
func (h *Handler) checkDestinationACL(r *http.Request, bucket string) error {
	predefined := r.URL.Query().Get("destinationPredefinedAcl")
	if h.acl == nil || predefined == "" {
		return nil
	}

	return h.acl.ValidatePredefinedACLGCS(r.Context(), bucket, aclScopeObject, predefined)
}

// applyBucketACLs applies the acl / defaultObjectAcl body fields and the
// predefinedAcl / predefinedDefaultObjectAcl query parameters of a buckets.insert
// or buckets.patch.
func (h *Handler) applyBucketACLs(r *http.Request, name string, body *bucketResource) error {
	q := r.URL.Query()

	err := h.applyACLRequest(r.Context(), aclTarget{bucket: name, scope: aclScopeBucket}, q.Get("predefinedAcl"), body.ACL)
	if err != nil {
		return err
	}

	return h.applyACLRequest(r.Context(),
		aclTarget{bucket: name, scope: aclScopeDefaultObject}, q.Get("predefinedDefaultObjectAcl"), body.DefaultObjectACL)
}

// objectACLAttrs folds a request's predefinedAcl and explicit acl into the
// insert-time attributes the backend applies atomically with the write.
func objectACLAttrs(attrs *storagedriver.GCSObjectAttrs, predefined string, entries []aclResource) *storagedriver.GCSObjectAttrs {
	if predefined == "" && len(entries) == 0 {
		return attrs
	}

	if attrs == nil {
		attrs = &storagedriver.GCSObjectAttrs{}
	}

	attrs.PredefinedACL = predefined

	if len(entries) > 0 {
		attrs.ACLJSON, _ = json.Marshal(entries)
	}

	return attrs
}

// withBucketACLs adds acl / defaultObjectAcl to a bucket view for projection=full,
// the projection the Go client requests. A bucket with UBLA on has none to show.
func (h *Handler) withBucketACLs(r *http.Request, res *bucketResource) {
	if h.acl == nil || r.URL.Query().Get("projection") != projectionFull {
		return
	}

	res.ACL = h.fetchACL(r, aclTarget{bucket: res.Name, scope: aclScopeBucket})
	res.DefaultObjectACL = h.fetchACL(r, aclTarget{bucket: res.Name, scope: aclScopeDefaultObject})
}

// withObjectACL adds acl to an object resource for projection=full: the ACL of
// the generation the resource describes. A write that has already happened
// answers without the ACL rather than fail.
func (h *Handler) withObjectACL(r *http.Request, res *objectResource) {
	if !h.wantsObjectACL(r) {
		return
	}

	gen, err := strconv.ParseInt(res.Generation, 10, 64)
	if err != nil {
		return
	}

	raw, err := h.acl.ListObjectACLGCS(r.Context(), res.Bucket, res.Name, gen)
	if err != nil {
		return
	}

	res.ACL, _ = h.decodeACLList(raw, r, aclTarget{bucket: res.Bucket, scope: aclScopeObject, object: res.Name, generation: gen})
}

// wantsObjectACL reports whether the request asks for object ACLs and the
// backend has them.
func (h *Handler) wantsObjectACL(r *http.Request) bool {
	return h.acl != nil && r.URL.Query().Get("projection") == projectionFull
}

// addListedACL adds the ACL a listing returned with the object, if any.
func (h *Handler) addListedACL(r *http.Request, info *storagedriver.ObjectInfo, res *objectResource) error {
	if info.ACLJSON == nil {
		return nil
	}

	var err error

	res.ACL, err = h.decodeACLList(info.ACLJSON, r,
		aclTarget{bucket: res.Bucket, scope: aclScopeObject, object: res.Name, generation: info.Generation})

	return err
}

func (h *Handler) fetchACL(r *http.Request, t aclTarget) []aclResource {
	raw, err := h.acl.ListACLGCS(r.Context(), t.bucket, t.scope, t.object)
	if err != nil {
		return nil
	}

	items, err := h.decodeACLList(raw, r, t)
	if err != nil {
		return nil
	}

	return items
}

// objectACLRoute reports whether objAndRest addresses an object's ACL
// ({object}/acl[/{entity}]) and returns the object name and entity. When the
// client escapes slashes in the object name (%2F, as the Go client and
// Terraform do) the escaped path is split, so an object whose name contains an
// "acl" segment is not mistaken for the sub-resource; otherwise a trailing
// acl or acl/{entity} on the decoded path is taken as the sub-resource.
func objectACLRoute(r *http.Request, objAndRest string) (object, entity string, ok bool) {
	if r.URL.RawPath != "" {
		return rawObjectACLRoute(r.URL.RawPath)
	}

	parts := strings.Split(objAndRest, "/")
	n := len(parts)

	switch {
	case n >= rawObjectACLCollection && parts[n-1] == subresACL:
		return strings.Join(parts[:n-1], "/"), "", true
	case n >= rawObjectACLWithEntity && parts[n-2] == subresACL:
		return strings.Join(parts[:n-2], "/"), parts[n-1], true
	}

	return "", "", false
}

func rawObjectACLRoute(rawPath string) (object, entity string, ok bool) {
	_, tail, found := strings.Cut(rawPath, "/o/")
	if !found {
		return "", "", false
	}

	segs := strings.Split(tail, "/")
	if len(segs) < rawObjectACLCollection || len(segs) > rawObjectACLWithEntity || segs[1] != subresACL {
		return "", "", false
	}

	object, err := url.PathUnescape(segs[0])
	if err != nil {
		return "", "", false
	}

	if len(segs) == rawObjectACLWithEntity {
		if entity, err = url.PathUnescape(segs[2]); err != nil {
			return "", "", false
		}
	}

	return object, entity, true
}

// serveObjectACL routes an object ACL request to the collection or entity
// handler.
func (h *Handler) serveObjectACL(w http.ResponseWriter, r *http.Request, bucket, object, entity string) {
	generation, err := objectGeneration(r.URL.Query())
	if err != nil {
		writeErr(w, err)
		return
	}

	t := aclTarget{bucket: bucket, scope: aclScopeObject, object: object}
	if generation != nil {
		t.generation = *generation
	}

	if entity == "" {
		h.aclCollection(w, r, t)
		return
	}

	h.aclEntity(w, r, t, entity)
}
