// Package streamanalytics serves the Azure Stream Analytics ARM API
// (Microsoft.StreamAnalytics/streamingjobs plus the nested transformations /
// inputs / outputs / functions child resources). Real armstreamanalytics
// StreamingJobsClient / InputsClient / OutputsClient / FunctionsClient /
// TransformationsClient requests hit this handler the same way they hit
// management.azure.com.
//
// Real Azure runs job CreateOrReplace, start and stop as long-running
// operations; the emulator completes them synchronously (sync-200/201) with
// provisioningState=Succeeded. The job start/stop/scale actions drive the
// jobState state machine (Created/Stopped/Failed -> Running -> Stopped), and an
// illegal transition is rejected with the 409 real ARM returns.
package streamanalytics

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/streamanalytics/driver"
)

const (
	providerName = "Microsoft.StreamAnalytics"
	jobType      = "streamingjobs"
	jobArmType   = providerName + "/" + jobType

	actionStart = "start"
	actionStop  = "stop"
	actionScale = "scale"

	actionTest             = "test"
	actionRetrieveDefaults = "retrievedefaultdefinition"
)

// Handler serves Microsoft.StreamAnalytics/streamingjobs (and nested child
// resources) ARM requests.
type Handler struct {
	store driver.StreamAnalytics
}

// New returns a Stream Analytics handler backed by store.
func New(store driver.StreamAnalytics) *Handler {
	return &Handler{store: store}
}

// claims reports whether r targets a Stream Analytics ARM URL. The provider and
// type are matched case-insensitively.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return strings.EqualFold(rp.Provider, providerName) &&
		strings.EqualFold(rp.ResourceType, jobType)
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, jobType)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))
		return
	}

	if rp.ResourceName == "" {
		h.listJobs(w, r, &rp)
		return
	}

	if rp.SubResource == "" {
		h.serveJob(w, r, &rp)
		return
	}

	if isJobAction(rp.SubResource) {
		h.serveJobAction(w, r, &rp)
		return
	}

	if isChildKind(rp.SubResource) {
		h.serveChild(w, r, &rp)
		return
	}

	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonInvalidResourceType, "unknown sub-resource "+rp.SubResource))
}

// serveJob routes the top-level job CRUD surface.
func (h *Handler) serveJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createJob(w, r, rp)
	case http.MethodPatch:
		h.updateJob(w, r, rp)
	case http.MethodGet:
		h.getJob(w, r, rp)
	case http.MethodDelete:
		h.deleteJob(w, r, rp)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// serveJobAction routes the POST job actions (start/stop/scale).
func (h *Handler) serveJobAction(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	switch strings.ToLower(rp.SubResource) {
	case actionStart:
		h.startJob(w, r, rp)
	case actionStop:
		h.stopJob(w, r, rp)
	case actionScale:
		h.scaleJob(w, r, rp)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonInvalidResourceType, "unknown action "+rp.SubResource))
	}
}

func (h *Handler) createJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "missing resourceGroups segment"))
		return
	}

	var req jobRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	children := embeddedChildren(req.Properties)

	// Check every child first: a refused request must not change the job.
	if err := h.checkEmbeddedChildren(r.Context(), rp, children); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	in := jobInputFromRequest(&req)

	j, created, err := h.store.CreateOrUpdateJob(
		r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, req.Location, &in)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	for _, c := range children {
		if err := h.upsertChild(r.Context(), rp, c.kind, c.body); err != nil {
			azurearm.WriteCErr(w, err)
			return
		}
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	h.writeJob(w, r, rp, &j, status)
}

// updateJob applies an ARM PATCH: only the supplied scalar fields are overlaid
// onto the stored job; the immutable location, computed fields and child
// resources are preserved (children cannot be modified via a job PATCH). A PATCH
// on a missing job is a 404.
func (h *Handler) updateJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existing, err := h.store.GetJob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var req jobRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	in := jobInputFromRequest(&req)

	j, _, err := h.store.CreateOrUpdateJob(
		r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, existing.Location, &in)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	h.writeJob(w, r, rp, &j, http.StatusOK)
}

func (h *Handler) getJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	j, err := h.store.GetJob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	h.writeJob(w, r, rp, &j, http.StatusOK)
}

func (h *Handler) deleteJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existed, err := h.store.DeleteJob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeDeleteStatus(w, existed)
}

func (h *Handler) listJobs(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	var (
		items []driver.StreamingJob
		err   error
	)

	if rp.ResourceGroup != "" {
		items, err = h.store.ListJobsByResourceGroup(r.Context(), rp.Subscription, rp.ResourceGroup)
	} else {
		items, err = h.store.ListJobsBySubscription(r.Context(), rp.Subscription)
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := jobListResponse{Value: make([]jobResponse, 0, len(items))}

	for i := range items {
		children, cerr := h.store.JobChildren(r.Context(), rp.Subscription, items[i].ResourceGroup, items[i].Name)
		if cerr != nil {
			azurearm.WriteCErr(w, cerr)
			return
		}

		out.Value = append(out.Value, toJobResponse(&items[i], children))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) startJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req startRequest
	if r.ContentLength != 0 && !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	j, err := h.store.StartJob(
		r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, req.OutputStartMode, req.OutputStartTime)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	h.writeJob(w, r, rp, &j, http.StatusOK)
}

func (h *Handler) stopJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	j, err := h.store.StopJob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	h.writeJob(w, r, rp, &j, http.StatusOK)
}

func (h *Handler) scaleJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req scaleRequest
	if r.ContentLength != 0 && !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	j, err := h.store.ScaleJob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, req.StreamingUnits)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	h.writeJob(w, r, rp, &j, http.StatusOK)
}

// writeJob loads the job's children and writes the embedded job response.
func (h *Handler) writeJob(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, j *driver.StreamingJob, status int,
) {
	children, err := h.store.JobChildren(r.Context(), rp.Subscription, rp.ResourceGroup, j.Name)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, status, toJobResponse(j, children))
}

// embeddedChild is a transformation, input, output or function in a job body.
type embeddedChild struct {
	kind string
	body *childBody
}

// embeddedChildren lists the children a job PUT body carries, so that a
// create-complete request materializes them.
func embeddedChildren(props *jobPropertiesRequest) []embeddedChild {
	if props == nil {
		return nil
	}

	var out []embeddedChild

	if props.Transformation != nil {
		out = append(out, embeddedChild{driver.KindTransformations, props.Transformation})
	}

	for _, group := range []struct {
		kind  string
		items []childBody
	}{
		{driver.KindInputs, props.Inputs},
		{driver.KindOutputs, props.Outputs},
		{driver.KindFunctions, props.Functions},
	} {
		for i := range group.items {
			out = append(out, embeddedChild{group.kind, &group.items[i]})
		}
	}

	return out
}

// checkEmbeddedChildren reports the first child the store would refuse. A child
// sent without properties keeps the ones it has.
func (h *Handler) checkEmbeddedChildren(ctx context.Context, rp *azurearm.ResourcePath, children []embeddedChild) error {
	for _, c := range children {
		if c.body.Name == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "embedded %s requires a name", c.kind)
		}

		properties := c.body.Properties

		if properties == nil {
			stored, err := h.store.GetChild(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName, c.kind, c.body.Name)
			if err != nil && !cerrors.IsNotFound(err) {
				return err
			}

			properties = stored.Properties
		}

		if err := driver.ValidateDefinition(c.kind, properties); err != nil {
			return err
		}
	}

	return nil
}

// upsertChild persists one embedded child under the job named by rp.
func (h *Handler) upsertChild(
	ctx context.Context, rp *azurearm.ResourcePath, kind string, body *childBody,
) error {
	_, _, err := h.store.CreateOrUpdateChild(
		ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName, kind, body.Name, body.Properties)

	return err
}

// isJobAction reports whether seg is a job-level POST action verb.
func isJobAction(seg string) bool {
	switch strings.ToLower(seg) {
	case actionStart, actionStop, actionScale:
		return true
	default:
		return false
	}
}

// isChildKind reports whether seg names one of the four child collections.
func isChildKind(seg string) bool {
	switch strings.ToLower(seg) {
	case driver.KindTransformations, driver.KindInputs,
		driver.KindOutputs, driver.KindFunctions:
		return true
	default:
		return false
	}
}

// writeDeleteStatus writes the idempotent ARM DELETE result: 200 when the
// resource existed, 204 when it did not.
func writeDeleteStatus(w http.ResponseWriter, existed bool) {
	if existed {
		w.WriteHeader(http.StatusOK)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// writeChildErr maps a child create error, translating a missing parent job
// (NotFound) into the ARM ParentResourceNotFound 404 real Azure returns.
func writeChildErr(w http.ResponseWriter, err error) {
	if cerrors.IsNotFound(err) {
		azurearm.WriteParentNotFound(w, err)
		return
	}

	azurearm.WriteCErr(w, err)
}
