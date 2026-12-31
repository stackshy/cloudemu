package objectstorage

import (
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// servePARs routes /p and /p/{parId} under a bucket.
func (h *Handler) servePARs(w http.ResponseWriter, r *http.Request, rt *route) {
	if rt.Rest == "" {
		switch r.Method {
		case http.MethodPost:
			h.createPAR(w, r, rt.Bucket)
		case http.MethodGet:
			h.listPARs(w, r, rt.Bucket)
		default:
			methodNotAllowed(w, r)
		}

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getPAR(w, r, rt.Bucket, rt.Rest)
	case http.MethodDelete:
		h.deletePAR(w, r, rt.Bucket, rt.Rest)
	default:
		methodNotAllowed(w, r)
	}
}

func (h *Handler) createPAR(w http.ResponseWriter, r *http.Request, bucket string) {
	var req createPARBody

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	spec := driver.OCIPARSpec{
		Name:                req.Name,
		ObjectName:          req.ObjectName,
		AccessType:          req.AccessType,
		BucketListingAction: req.BucketListingAction,
	}

	if req.TimeExpires != "" {
		expires, err := time.Parse(time.RFC3339, req.TimeExpires)
		if err != nil {
			ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "timeExpires must be an RFC3339 timestamp: "+err.Error()))

			return
		}

		spec.TimeExpires = expires
	}

	par, err := h.extras.CreatePAR(r.Context(), bucket, spec)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	body := toPARBody(par)
	body.AccessURI = par.AccessURI
	body.FullPath = baseURL(r) + par.AccessURI

	ocirest.WriteJSON(w, r, http.StatusOK, body)
}

func (h *Handler) listPARs(w http.ResponseWriter, r *http.Request, bucket string) {
	pars, err := h.extras.ListPARs(r.Context(), bucket, r.URL.Query().Get("objectNamePrefix"))
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	out := make([]parBody, 0, len(pars))
	for i := range pars {
		out = append(out, toPARBody(&pars[i]))
	}

	writePage(w, r, out, func(p parBody) string { return p.ID })
}

func (h *Handler) getPAR(w http.ResponseWriter, r *http.Request, bucket, parID string) {
	par, err := h.extras.GetPAR(r.Context(), bucket, parID)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, toPARBody(par))
}

func (h *Handler) deletePAR(w http.ResponseWriter, r *http.Request, bucket, parID string) {
	if err := h.extras.DeletePAR(r.Context(), bucket, parID); err != nil {
		writeDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

// baseURL is the scheme and host the caller reached the emulator on.
func baseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	return scheme + "://" + r.Host
}

// IsPARRedemption reports whether path redeems a pre-authenticated request,
// which carries its token in place of a request signature.
func IsPARRedemption(path string) bool {
	rt, ok := parsePath(path)

	return ok && rt.PARToken != ""
}

// servePAR redeems a pre-authenticated request: /p/{token}/n/{ns}/b/{b}/o/{o}.
// The token stands in for authentication, so only the object read and write
// the request authorizes, and a bucket listing when it allows one, are served
// here.
func (h *Handler) servePAR(w http.ResponseWriter, r *http.Request, rt *route) {
	par, err := h.extras.ResolvePAR(r.Context(), rt.PARToken)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	if !h.namespaceOK(w, r, rt.Namespace) {
		return
	}

	if rt.Sub == subObjects && rt.Rest == "" && h.extras.PARAllowsListing(par) {
		h.listPARObjects(w, r, rt, par)
		return
	}

	h.redeemPARObject(w, r, rt, par)
}

// redeemPARObject serves the object read or write a resolved PAR authorizes.
func (h *Handler) redeemPARObject(
	w http.ResponseWriter, r *http.Request, rt *route, par *driver.OCIPreauthenticatedRequest,
) {
	if rt.Sub != subObjects || rt.Rest == "" {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "a pre-authenticated request addresses an object under /o/"))

		return
	}

	if rt.Bucket != par.Bucket {
		ocirest.WriteDriverError(w, r, cerrors.NewReason(cerrors.PermissionDenied, ocirest.ReasonNotAuthenticated,
			"pre-authenticated request is scoped to bucket "+par.Bucket))

		return
	}

	if !h.extras.PARAllows(par, parAccess(r.Method), rt.Rest) {
		ocirest.WriteDriverError(w, r, cerrors.NewReason(cerrors.PermissionDenied, ocirest.ReasonNotAuthenticated,
			"pre-authenticated request does not authorize "+r.Method+" on "+rt.Rest))

		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.getObject(w, r, par.Bucket, rt.Rest)
	default:
		h.putObject(w, r, par.Bucket, rt.Rest)
	}
}

// parAccess is the access the method needs, "" for one no request grants.
func parAccess(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead:
		return driver.PARAccessRead
	case http.MethodPut:
		return driver.PARAccessWrite
	default:
		return ""
	}
}

// listPARObjects lists a bucket through a ListObjects PAR, scoped to the PAR's
// bucket and objectName prefix.
func (h *Handler) listPARObjects(
	w http.ResponseWriter, r *http.Request, rt *route, par *driver.OCIPreauthenticatedRequest,
) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, r)
		return
	}

	if rt.Bucket != par.Bucket {
		ocirest.WriteDriverError(w, r, cerrors.NewReason(cerrors.PermissionDenied, ocirest.ReasonNotAuthenticated,
			"pre-authenticated request is scoped to bucket "+par.Bucket))

		return
	}

	opts := listOptions(r)

	switch {
	case strings.HasPrefix(opts.Prefix, par.ObjectName):
	case strings.HasPrefix(par.ObjectName, opts.Prefix):
		opts.Prefix = par.ObjectName
	default:
		ocirest.WriteJSON(w, r, http.StatusOK, listObjectsBody{Objects: []objectSummaryBody{}})
		return
	}

	h.listObjectsWith(w, r, par.Bucket, &opts)
}

func toPARBody(par *driver.OCIPreauthenticatedRequest) parBody {
	return parBody{
		ID:                  par.ID,
		Name:                par.Name,
		ObjectName:          par.ObjectName,
		AccessType:          par.AccessType,
		BucketListingAction: par.BucketListingAction,
		TimeCreated:         par.TimeCreated,
		TimeExpires:         par.TimeExpires,
	}
}
