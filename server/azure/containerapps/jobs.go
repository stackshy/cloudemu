package containerapps

import (
	"context"
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure/containerapps"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const (
	typeJobs             = "jobs"
	subResExecutions     = "executions"
	actionStart          = "start"
	actionStop           = "stop"
	armTypeJob           = providerName + "/" + typeJobs
	armTypeJobExecution  = armTypeJob + "/" + subResExecutions
	codeEnvNotFound      = "ManagedEnvironmentNotFound"
	codeEnvInUse         = "ManagedEnvironmentHasContainerApps"
	codeExecutionMissing = "JobExecutionNotFound"
	// stopExecutionDepth is the depth of jobs/{j}/executions/{e}/stop.
	stopExecutionDepth = 4
	// childNameDepth is the depth of jobs/{j}/executions/{e}.
	childNameDepth = 3
	childDepth     = 2
)

// JobStore is the jobs part of the Container Apps backend.
type JobStore interface {
	CreateOrUpdateJob(ctx context.Context, sub, rg, name string, in *containerapps.JobInput) (containerapps.Job, bool, error)
	UpdateJob(
		ctx context.Context, sub, rg, name string, change func(containerapps.Job) (*containerapps.JobInput, error),
	) (containerapps.Job, error)
	GetJob(ctx context.Context, sub, rg, name string) (containerapps.Job, error)
	DeleteJob(ctx context.Context, sub, rg, name string) (bool, error)
	ListJobsByResourceGroup(ctx context.Context, sub, rg string) ([]containerapps.Job, error)
	ListJobsBySubscription(ctx context.Context, sub string) ([]containerapps.Job, error)
	ListJobSecrets(ctx context.Context, sub, rg, name string) ([]containerapps.AppSecret, error)

	StartJob(
		ctx context.Context, sub, rg, name string, override *containerapps.JobTemplate,
	) (containerapps.JobExecution, error)
	StopJob(ctx context.Context, sub, rg, name string) ([]containerapps.JobExecution, error)
	StopJobExecution(ctx context.Context, sub, rg, name, execution string) error
	ListJobExecutions(ctx context.Context, sub, rg, name string) ([]containerapps.JobExecution, error)
	GetJobExecution(ctx context.Context, sub, rg, name, execution string) (containerapps.JobExecution, error)
}

type jobProps struct {
	ProvisioningState   string                          `json:"provisioningState,omitempty"`
	EnvironmentID       string                          `json:"environmentId,omitempty"`
	WorkloadProfileName string                          `json:"workloadProfileName,omitempty"`
	Configuration       *containerapps.JobConfiguration `json:"configuration,omitempty"`
	Template            *containerapps.JobTemplate      `json:"template,omitempty"`
}

// jobResource is the ARM body of a job, in requests and responses.
type jobResource struct {
	ID         string              `json:"id,omitempty"`
	Name       string              `json:"name,omitempty"`
	Type       string              `json:"type,omitempty"`
	Location   string              `json:"location"`
	Tags       map[string]string   `json:"tags,omitempty"`
	Identity   *armManagedIdentity `json:"identity,omitempty"`
	Properties jobProps            `json:"properties"`
}

type executionTemplate struct {
	Containers     []containerapps.JobContainer `json:"containers,omitempty"`
	InitContainers []containerapps.JobContainer `json:"initContainers,omitempty"`
}

type executionProps struct {
	Status    string            `json:"status"`
	StartTime string            `json:"startTime"`
	EndTime   string            `json:"endTime,omitempty"`
	Template  executionTemplate `json:"template"`
}

type executionResource struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Type       string         `json:"type"`
	Properties executionProps `json:"properties"`
}

// executionBase is what the start action returns.
type executionBase struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (h *Handler) serveJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch sub := strings.ToLower(rp.SubResource); {
	case rp.ResourceName == "":
		writeList(w, r, rp, h.store.ListJobsByResourceGroup, h.store.ListJobsBySubscription, toJobResponse)
	case sub == subResExecutions:
		h.serveExecutions(w, r, rp)
	case sub == actionStop:
		h.stopJob(w, r, rp)
	case sub == actionStart && rp.Depth <= childDepth:
		h.startJob(w, r, rp)
	case strings.EqualFold(sub, actionListSecrets) && rp.Depth <= childDepth:
		h.listJobSecrets(w, r, rp)
	case azurearm.GuardLeaf(w, r, rp, "authConfigs", "detectors"):
	default:
		h.serveJobResource(w, r, rp)
	}
}

func (h *Handler) serveJobResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.putJob(w, r, rp)
	case http.MethodPatch:
		h.patchJob(w, r, rp)
	case http.MethodGet:
		job, err := h.store.GetJob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
		if err != nil {
			writeJobErr(w, rp, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toJobResponse(&job))
	case http.MethodDelete:
		existed, err := h.store.DeleteJob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		writeDeleteStatus(w, existed)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) putJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req jobResource
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	job, created, err := h.store.CreateOrUpdateJob(
		r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, toJobInput(&req))
	if err != nil {
		writeEnvironmentErr(w, err)
		return
	}

	writePut(w, r, rp, created, job.Location, toJobResponse(&job))
}

func (h *Handler) patchJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, err := h.store.GetJob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName); err != nil {
		writeJobErr(w, rp, err)
		return
	}

	var patch map[string]any
	if !azurearm.DecodeJSON(w, r, &patch) {
		return
	}

	// Unlike an app or an environment, a job patch has no location.
	delete(patch, "location")

	job, err := h.store.UpdateJob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName,
		func(cur containerapps.Job) (*containerapps.JobInput, error) {
			body := jobBody(&cur)

			var merged jobResource
			if err := applyPatch(body, patch, &merged); err != nil {
				return nil, err
			}

			return toJobInput(&merged), nil
		})
	if err != nil {
		writeEnvironmentErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toJobResponse(&job))
}

// startJob serves POST jobs/{j}/start. The body is optional and replaces the
// job's containers for this run.
func (h *Handler) startJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	var body executionTemplate
	if r.ContentLength != 0 && !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	exec, err := h.store.StartJob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName,
		&containerapps.JobTemplate{Containers: body.Containers, InitContainers: body.InitContainers})
	if err != nil {
		writeJobErr(w, rp, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, executionBase{ID: executionID(&exec), Name: exec.Name})
}

// stopJob serves POST jobs/{j}/stop, which stops every running execution. The
// Azure CLI stops a single one with POST jobs/{j}/stop/{execution}.
func (h *Handler) stopJob(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, childNameDepth) {
		return
	}

	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	if rp.SubResourceName != "" {
		h.stopExecution(w, r, rp)
		return
	}

	stopped, err := h.store.StopJob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		writeJobErr(w, rp, err)
		return
	}

	writeExecutions(w, stopped)
}

func (h *Handler) stopExecution(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	err := h.store.StopJobExecution(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
	if err != nil {
		h.writeExecutionErr(w, r, rp, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// serveExecutions serves jobs/{j}/executions[/{e}[/stop]].
func (h *Handler) serveExecutions(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch {
	case azurearm.TooDeep(w, r, rp, stopExecutionDepth):
	case strings.EqualFold(rp.SubResourceAction, actionStop) && r.Method == http.MethodPost:
		h.stopExecution(w, r, rp)
	case rp.SubResourceAction != "" && !strings.EqualFold(rp.SubResourceAction, actionStop):
		azurearm.WriteUnknownType(w, r, rp)
	case rp.SubResourceAction != "" || r.Method != http.MethodGet:
		writeMethodNotAllowed(w)
	case rp.SubResourceName != "":
		h.getExecution(w, r, rp)
	default:
		execs, err := h.store.ListJobExecutions(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
		if err != nil {
			writeJobErr(w, rp, err)
			return
		}

		writeExecutions(w, execs)
	}
}

func (h *Handler) getExecution(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	exec, err := h.store.GetJobExecution(
		r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
	if err != nil {
		h.writeExecutionErr(w, r, rp, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toExecutionResponse(&exec))
}

func (h *Handler) listJobSecrets(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	secrets, err := h.store.ListJobSecrets(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		writeJobErr(w, rp, err)
		return
	}

	writeSecrets(w, secrets)
}

func writeExecutions(w http.ResponseWriter, execs []containerapps.JobExecution) {
	out := listEnvelope[executionResource]{Value: make([]executionResource, 0, len(execs))}
	for i := range execs {
		out.Value = append(out.Value, toExecutionResponse(&execs[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// writeJobErr writes ARM's ResourceNotFound for a missing job.
func writeJobErr(w http.ResponseWriter, rp *azurearm.ResourcePath, err error) {
	if cerrors.IsNotFound(err) {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound",
			azurearm.ResourceNotFoundMessage(armTypeJob+"/"+rp.ResourceName, rp.ResourceGroup))
		return
	}

	azurearm.WriteCErr(w, err)
}

// writeExecutionErr tells a missing execution from a missing job.
func (h *Handler) writeExecutionErr(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, err error) {
	_, jobErr := h.store.GetJob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if jobErr == nil && cerrors.IsNotFound(err) {
		azurearm.WriteError(w, http.StatusNotFound, codeExecutionMissing, cerrors.Message(err))
		return
	}

	writeJobErr(w, rp, err)
}

func executionID(e *containerapps.JobExecution) string {
	return e.JobID + "/" + subResExecutions + "/" + e.Name
}

func toExecutionResponse(e *containerapps.JobExecution) executionResource {
	props := executionProps{
		Status:    e.Status,
		StartTime: e.StartTime.UTC().Format(time.RFC3339),
		Template:  executionTemplate{Containers: e.Template.Containers, InitContainers: e.Template.InitContainers},
	}
	if !e.EndTime.IsZero() {
		props.EndTime = e.EndTime.UTC().Format(time.RFC3339)
	}

	return executionResource{ID: executionID(e), Name: e.Name, Type: armTypeJobExecution, Properties: props}
}

// jobBody renders the stored job with its secret values. Only toJobResponse may
// be sent to a client.
func jobBody(j *containerapps.Job) jobResource {
	return jobResource{
		ID: j.ARMID(), Name: j.Name, Type: armTypeJob, Location: j.Location, Tags: j.Tags,
		Identity: toIdentityResponse(&j.ManagedIdentity),
		Properties: jobProps{
			ProvisioningState:   provisioningSucceeded,
			EnvironmentID:       j.EnvironmentID,
			WorkloadProfileName: j.WorkloadProfileName,
			Configuration:       &j.Configuration,
			Template:            &j.Template,
		},
	}
}

// toJobResponse renders the job as a read returns it: secrets carry no value.
func toJobResponse(j *containerapps.Job) jobResource {
	cfg := j.Configuration
	cfg.Secrets = make([]containerapps.AppSecret, 0, len(j.Configuration.Secrets))

	for _, s := range j.Configuration.Secrets {
		s.Value = ""
		cfg.Secrets = append(cfg.Secrets, s)
	}

	out := jobBody(j)
	out.Properties.Configuration = &cfg

	return out
}

func toJobInput(req *jobResource) *containerapps.JobInput {
	in := &containerapps.JobInput{
		Location: req.Location, Tags: req.Tags,
		EnvironmentID: req.Properties.EnvironmentID, WorkloadProfileName: req.Properties.WorkloadProfileName,
	}
	in.IdentityType, in.UserAssignedIDs = identityInput(req.Identity)

	if c := req.Properties.Configuration; c != nil {
		in.Configuration = *c
	}

	if t := req.Properties.Template; t != nil {
		in.Template = *t
	}

	return in
}
