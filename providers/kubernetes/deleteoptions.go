package kubernetes

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1validation "k8s.io/apimachinery/pkg/apis/meta/v1/validation"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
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
// been written.
func withDeleteOptions(w http.ResponseWriter, r *http.Request, route *Route) (*http.Request, bool) {
	opts, ok := readDeleteOptions(w, r, route)
	if !ok {
		return nil, false
	}

	if errs := metav1validation.ValidateDeleteOptions(&opts); len(errs) > 0 {
		writeInvalidOptions(w, "DeleteOptions", errs)

		return nil, false
	}

	out := r.WithContext(context.WithValue(r.Context(), deleteOptionsKey{}, opts))

	if slices.Contains(opts.DryRun, metav1.DryRunAll) {
		u := *r.URL
		q := u.Query()
		q.Set(queryDryRun, dryRunQueryValue)
		u.RawQuery = q.Encode()
		out.URL = &u
	}

	return out, true
}

// deleteOptionsFrom returns the options withDeleteOptions stored on r.
func deleteOptionsFrom(r *http.Request) metav1.DeleteOptions {
	opts, _ := r.Context().Value(deleteOptionsKey{}).(metav1.DeleteOptions)

	return opts
}

// readDeleteOptions decodes the body, which for an eviction is an Eviction
// carrying the options. As in the apiserver, a delete with no body takes its
// options from the query.
func readDeleteOptions(w http.ResponseWriter, r *http.Request, route *Route) (metav1.DeleteOptions, bool) {
	var opts metav1.DeleteOptions

	eviction := route.Subresource == subresourceEviction

	body, err := io.ReadAll(r.Body)
	if err != nil {
		k8sstatus.WriteBadRequest(w, "k8s api: read body: "+err.Error())

		return opts, false
	}

	r.Body = http.NoBody

	if len(body) == 0 {
		if eviction {
			return opts, true
		}

		return queryDeleteOptions(w, r.URL.Query())
	}

	if strings.Contains(r.Header.Get("Content-Type"), "yaml") {
		if body, err = yaml.ToJSON(body); err != nil {
			k8sstatus.WriteBadRequest(w, "k8s api: decode body: "+err.Error())

			return opts, false
		}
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

	if ev.Name != route.Name {
		k8sstatus.WriteBadRequest(w, "name in URL does not match name in Eviction object")

		return opts, false
	}

	if ev.DeleteOptions != nil {
		opts = *ev.DeleteOptions
	}

	return opts, true
}

// queryDeleteOptions reads the DeleteOptions a client states as query
// parameters.
func queryDeleteOptions(w http.ResponseWriter, q url.Values) (metav1.DeleteOptions, bool) {
	opts := metav1.DeleteOptions{DryRun: q[queryDryRun]}

	if v := q.Get("propagationPolicy"); v != "" {
		policy := metav1.DeletionPropagation(v)
		opts.PropagationPolicy = &policy
	}

	if v := q.Get("gracePeriodSeconds"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			k8sstatus.WriteBadRequest(w, "k8s api: gracePeriodSeconds: "+err.Error())

			return opts, false
		}

		opts.GracePeriodSeconds = &n
	}

	if v := q.Get("orphanDependents"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			k8sstatus.WriteBadRequest(w, "k8s api: orphanDependents: "+err.Error())

			return opts, false
		}

		opts.OrphanDependents = &b //nolint:staticcheck // SA1019: the apiserver still honors orphanDependents.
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
	k8sstatus.WriteJSON(w, http.StatusConflict, &status)

	return false
}
