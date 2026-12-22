package kubernetes

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"

	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// kindStatus is the kind of an error response body.
const kindStatus = "Status"

type deleteOptionsKey struct{}

// preconditionError is the cause the apiserver puts in a precondition conflict.
type preconditionError string

func (e preconditionError) Error() string { return string(e) }

// withDeleteOptions is the one parse of a delete's DeleteOptions, for single
// deletes, deletecollection and eviction. kubectl and client-go state them in
// the body: a dryRun there is copied to the query, where isDryRun reads it, and
// the rest travels in the request context. It returns false once an error has
// been written. propagationPolicy and gracePeriodSeconds are not acted on.
func withDeleteOptions(w http.ResponseWriter, r *http.Request, eviction bool) (*http.Request, bool) {
	opts, ok := readDeleteOptions(w, r, eviction)
	if !ok {
		return nil, false
	}

	out := r.WithContext(context.WithValue(r.Context(), deleteOptionsKey{}, opts))

	if slices.Contains(opts.DryRun, metav1.DryRunAll) {
		u := *r.URL
		q := u.Query()
		q.Set("dryRun", dryRunQueryValue)
		u.RawQuery = q.Encode()
		out.URL = &u
	}

	return out, true
}

// readDeleteOptions decodes the body, which for an eviction is an Eviction
// carrying the options. An empty body means no options.
func readDeleteOptions(w http.ResponseWriter, r *http.Request, eviction bool) (metav1.DeleteOptions, bool) {
	var opts metav1.DeleteOptions

	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeBadRequest(w, "k8s api: read body: "+err.Error())

		return opts, false
	}

	r.Body = http.NoBody

	if len(body) == 0 {
		return opts, true
	}

	clone := r.Clone(r.Context())
	clone.Body = io.NopCloser(bytes.NewReader(body))

	if !eviction {
		ok := readJSON(w, clone, &opts)

		return opts, ok
	}

	var ev policyv1.Eviction
	if !readJSON(w, clone, &ev) {
		return opts, false
	}

	if ev.DeleteOptions != nil {
		opts = *ev.DeleteOptions
	}

	return opts, true
}

// checkPreconditions answers 409 Conflict, as the apiserver does, when the
// delete names a uid or resourceVersion that obj no longer has.
func checkPreconditions(w http.ResponseWriter, r *http.Request, kind string, obj metav1.Object) bool {
	opts, _ := r.Context().Value(deleteOptionsKey{}).(metav1.DeleteOptions)

	pre := opts.Preconditions
	if pre == nil {
		return true
	}

	var cause preconditionError

	switch {
	case pre.UID != nil && *pre.UID != obj.GetUID():
		cause = preconditionError(fmt.Sprintf("the UID in the precondition (%s) does not match the UID in record (%s). "+
			"The object might have been modified", *pre.UID, obj.GetUID()))
	case pre.ResourceVersion != nil && *pre.ResourceVersion != obj.GetResourceVersion():
		cause = preconditionError(fmt.Sprintf("the ResourceVersion in the precondition (%s) does not match the "+
			"ResourceVersion in record (%s). The object might have been modified", *pre.ResourceVersion, obj.GetResourceVersion()))
	default:
		return true
	}

	gr := schema.GroupResource{Resource: kind}
	if route := parseRoute(r.URL.Path); route != nil {
		gr.Group = route.APIGroup
	}

	status := apierrors.NewConflict(gr, obj.GetName(), cause).ErrStatus
	status.TypeMeta = metav1.TypeMeta{Kind: kindStatus, APIVersion: apiVersionV1}
	writeJSON(w, http.StatusConflict, &status)

	return false
}
