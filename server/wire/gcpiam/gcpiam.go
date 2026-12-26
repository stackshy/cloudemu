// Package gcpiam serves the google.iam.v1 resource verbs (getIamPolicy,
// setIamPolicy, testIamPermissions) for GCP handlers whose resources have no
// IAM model of their own. A handler resolves the resource, checks it exists,
// and hands the verb to Serve with the full resource name as the policy key.
package gcpiam

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
)

// The google.iam.v1 resource verbs.
const (
	VerbGet  = "getIamPolicy"
	VerbSet  = "setIamPolicy"
	VerbTest = "testIamPermissions"
)

// Store is the resource IAM driver a handler hands to this package, which
// answers the IAM verbs of the handler's own resources from it.
type Store = driver.ResourceIAM

// IsVerb reports whether s is one of the IAM resource verbs.
func IsVerb(s string) bool {
	return s == VerbGet || s == VerbSet || s == VerbTest
}

// SplitVerb splits an IAM verb off the last path segment, accepting both the
// colon form (".../tables/t:getIamPolicy") and compute's slash form
// (".../subnetworks/s/getIamPolicy"). A segment with no IAM verb returns
// (seg, "").
func SplitVerb(seg string) (resource, verb string) {
	if i := strings.LastIndex(seg, ":"); i >= 0 && IsVerb(seg[i+1:]) {
		return seg[:i], seg[i+1:]
	}

	if i := strings.LastIndex(seg, "/"); i >= 0 && IsVerb(seg[i+1:]) {
		return seg[:i], seg[i+1:]
	}

	return seg, ""
}

type setRequest struct {
	Policy     *driver.Policy `json:"policy"`
	UpdateMask string         `json:"updateMask"`
	// Bindings and Etag are compute's legacy top-level request fields.
	Bindings []driver.Binding `json:"bindings"`
	Etag     string           `json:"etag"`
}

type permissions struct {
	Permissions []string `json:"permissions,omitempty"`
}

// Serve answers one IAM verb on the resource keyed name. getIamPolicy accepts
// GET (query options) or POST (body options); the other verbs are POST only.
// The caller has already checked that the resource exists.
func Serve(w http.ResponseWriter, r *http.Request, verb, name string, s Store) {
	if r.Method != http.MethodPost && (verb != VerbGet || r.Method != http.MethodGet) {
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return
	}

	if s == nil {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "no resource IAM driver is configured")
		return
	}

	switch verb {
	case VerbGet:
		pol, err := s.GetIamPolicy(r.Context(), name)
		if err != nil {
			WriteErr(w, err)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, pol)
	case VerbSet:
		setPolicy(w, r, name, s)
	case VerbTest:
		testPermissions(w, r, name, s)
	default:
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown IAM verb "+verb)
	}
}

func testPermissions(w http.ResponseWriter, r *http.Request, name string, s Store) {
	var req permissions
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	held, err := s.TestIamPermissions(r.Context(), name, req.Permissions)
	if err != nil {
		WriteErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, permissions{Permissions: held})
}

func setPolicy(w http.ResponseWriter, r *http.Request, name string, s Store) {
	var req setRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	pol := driver.Policy{Bindings: req.Bindings, Etag: req.Etag}
	if req.Policy != nil {
		pol = *req.Policy
	}

	out, err := s.SetIamPolicy(r.Context(), name, pol, req.UpdateMask)
	if err != nil {
		WriteErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, out)
}

// DeletePolicies drops the policies of a resource the handler just deleted, and
// of everything below it. A server without a resource IAM driver keeps none.
func DeletePolicies(ctx context.Context, s Store, name string) {
	if s != nil {
		s.DeleteIamPolicies(ctx, name)
	}
}

// WriteErr writes a failed IAM verb: a stale etag (driver.ErrAborted) is the
// real 409 ABORTED, anything else maps through gcprest.WriteCErr.
func WriteErr(w http.ResponseWriter, err error) {
	if errors.Is(err, driver.ErrAborted) {
		gcprest.WriteError(w, http.StatusConflict, "aborted", err.Error())
		return
	}

	gcprest.WriteCErr(w, err)
}

// ComputeName returns the full resource name of the compute resource rp
// addresses ("projects/{p}/zones/{z}/disks/{d}", "projects/{p}/global/images/{i}"),
// the key its policy is stored under.
//
//nolint:gocritic // rp is a request-scoped value
func ComputeName(rp gcprest.ResourcePath) string {
	link := gcprest.SelfLink("", rp.Project, rp.Scope, rp.ScopeName, rp.ResourceType, rp.ResourceName)

	return strings.TrimPrefix(link, "/compute/v1/")
}

// ServeCompute answers the IAM verb in rp.Action on a compute resource once
// exists confirms the resource is there, so a missing resource is a 404.
//
//nolint:gocritic // rp is a request-scoped value
func ServeCompute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, s Store, exists func() error) {
	if err := exists(); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	Serve(w, r, rp.Action, ComputeName(rp), s)
}
