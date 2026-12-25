// Package containerapps serves the Azure Container Apps ARM API
// (Microsoft.App/managedEnvironments, their daprComponents and storages
// children, Microsoft.App/containerApps, and Microsoft.App/jobs with their
// executions). Real armappcontainers clients hit this handler the same way they
// hit management.azure.com.
//
// The SDK's create/delete are Begin* pollers. The work is done before the reply:
// a create returns 201 with the finished resource and an Azure-AsyncOperation
// URL that reports Succeeded (the Azure CLI needs that header), a replace
// returns 200, and a delete returns 200/204.
package containerapps

import (
	"context"
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/azure/containerapps"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const (
	providerName      = "Microsoft.App"
	typeEnvironments  = "managedEnvironments"
	typeContainerApps = "containerApps"
	typeLocations     = "locations"

	subResOperationStatuses = "operationStatuses"
	defaultLocation         = "eastus" // for the status URL of a resource without a location

	// subResourceRevisions is the sub-resource segment for a container app's
	// revisions (.../containerApps/{app}/revisions[/{rev}[/{action}]]).
	subResourceRevisions = "revisions"
	revisionActionDepth  = 4

	actionActivate   = "activate"
	actionDeactivate = "deactivate"
	actionRestart    = "restart"
)

// Store is the minimal Container Apps backend the handler needs.
// *containerapps.Mock satisfies it.
type Store interface {
	CreateOrUpdateEnvironment(
		ctx context.Context, sub, rg, name string, in containerapps.EnvironmentInput,
	) (containerapps.Environment, bool, error)
	UpdateEnvironment(
		ctx context.Context, sub, rg, name string,
		change func(containerapps.Environment) (containerapps.EnvironmentInput, error),
	) (containerapps.Environment, error)
	GetEnvironment(ctx context.Context, sub, rg, name string) (containerapps.Environment, error)
	DeleteEnvironment(ctx context.Context, sub, rg, name string) (bool, error)
	ListEnvironmentsByResourceGroup(ctx context.Context, sub, rg string) ([]containerapps.Environment, error)
	ListEnvironmentsBySubscription(ctx context.Context, sub string) ([]containerapps.Environment, error)

	CreateOrUpdateApp(
		ctx context.Context, sub, rg, name string, in *containerapps.AppInput,
	) (containerapps.ContainerApp, bool, error)
	UpdateApp(
		ctx context.Context, sub, rg, name string,
		change func(containerapps.ContainerApp) (*containerapps.AppInput, error),
	) (containerapps.ContainerApp, error)
	GetApp(ctx context.Context, sub, rg, name string) (containerapps.ContainerApp, error)
	DeleteApp(ctx context.Context, sub, rg, name string) (bool, error)
	ListAppsByResourceGroup(ctx context.Context, sub, rg string) ([]containerapps.ContainerApp, error)
	ListAppsBySubscription(ctx context.Context, sub string) ([]containerapps.ContainerApp, error)
	ListAppSecrets(ctx context.Context, sub, rg, name string) ([]containerapps.AppSecret, error)

	ListRevisions(ctx context.Context, sub, rg, app string) ([]containerapps.Revision, error)
	GetRevision(ctx context.Context, sub, rg, app, rev string) (containerapps.Revision, error)
	ActivateRevision(ctx context.Context, sub, rg, app, rev string) error
	DeactivateRevision(ctx context.Context, sub, rg, app, rev string) error
	RestartRevision(ctx context.Context, sub, rg, app, rev string) error

	PutDaprComponent(
		ctx context.Context, sub, rg, env string, c *containerapps.DaprComponent,
	) (containerapps.DaprComponent, error)
	GetDaprComponent(ctx context.Context, sub, rg, env, name string) (containerapps.DaprComponent, error)
	DeleteDaprComponent(ctx context.Context, sub, rg, env, name string) (bool, error)
	ListDaprComponents(ctx context.Context, sub, rg, env string) ([]containerapps.DaprComponent, error)

	PutEnvStorage(ctx context.Context, sub, rg, env string, s *containerapps.EnvStorage) (containerapps.EnvStorage, error)
	GetEnvStorage(ctx context.Context, sub, rg, env, name string) (containerapps.EnvStorage, error)
	DeleteEnvStorage(ctx context.Context, sub, rg, env, name string) (bool, error)
	ListEnvStorages(ctx context.Context, sub, rg, env string) ([]containerapps.EnvStorage, error)

	JobStore

	PurgeResourceGroup(ctx context.Context, sub, rg string) error
}

// Handler serves Microsoft.App ARM requests.
type Handler struct {
	store Store
}

// New returns a Container Apps handler backed by store.
func New(store Store) *Handler {
	return &Handler{store: store}
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims reports whether r targets a Microsoft.App managedEnvironments,
// containerApps, jobs or operation status URL. Provider and type are matched case-insensitively because
// SDK URL templates and hand-written tooling differ in casing.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok || !strings.EqualFold(rp.Provider, providerName) {
		return false
	}

	return strings.EqualFold(rp.ResourceType, typeEnvironments) ||
		strings.EqualFold(rp.ResourceType, typeContainerApps) ||
		strings.EqualFold(rp.ResourceType, typeJobs) ||
		isOperationStatus(&rp)
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims,
		typeEnvironments,
		typeContainerApps,
		typeJobs,
		typeLocations+"/"+subResOperationStatuses,
	)
}

func isOperationStatus(rp *azurearm.ResourcePath) bool {
	return strings.EqualFold(rp.ResourceType, typeLocations) && strings.EqualFold(rp.SubResource, subResOperationStatuses)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")
		return
	}

	switch {
	case isOperationStatus(&rp):
		serveOperationStatus(w, r, &rp)
	case strings.EqualFold(rp.ResourceType, typeEnvironments):
		h.serveEnvironment(w, r, &rp)
	case strings.EqualFold(rp.ResourceType, typeJobs):
		h.serveJob(w, r, &rp)
	default:
		h.serveApp(w, r, &rp)
	}
}

// PurgeResourceGroup deletes every Container Apps resource under sub/rg so a
// resource-group delete cascades into them (resourcegroups.ResourceGroupPurger).
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	return h.store.PurgeResourceGroup(ctx, subscription, resourceGroup)
}

func (h *Handler) serveEnvironment(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceName == "" {
		h.listEnvironments(w, r, rp)
		return
	}

	switch {
	case strings.EqualFold(rp.SubResource, subResourceDapr):
		h.serveDapr(w, r, rp)
		return
	case strings.EqualFold(rp.SubResource, subResourceStorages):
		h.serveEnvStorage(w, r, rp)
		return
	}

	if azurearm.GuardLeaf(w, r, rp, "certificates", "managedCertificates") {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.putEnvironment(w, r, rp)
	case http.MethodPatch:
		h.patchEnvironment(w, r, rp)
	case http.MethodGet:
		h.getEnvironment(w, r, rp)
	case http.MethodDelete:
		h.deleteEnvironment(w, r, rp)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (h *Handler) putEnvironment(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "missing resourceGroups segment")
		return
	}

	var req envRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	env, created, err := h.store.CreateOrUpdateEnvironment(
		r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, toEnvInput(&req))
	if err != nil {
		writePutErr(w, err)
		return
	}

	writePut(w, r, rp, created, env.Location, toEnvResponse(&env))
}

// patchEnvironment serves ManagedEnvironments.Update, a JSON merge patch.
func (h *Handler) patchEnvironment(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var patch map[string]any
	if !azurearm.DecodeJSON(w, r, &patch) {
		return
	}

	env, err := h.store.UpdateEnvironment(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName,
		func(cur containerapps.Environment) (containerapps.EnvironmentInput, error) {
			var merged envRequest
			if err := applyPatch(toEnvResponse(&cur), patch, &merged); err != nil {
				return containerapps.EnvironmentInput{}, err
			}

			return toEnvInput(&merged), nil
		})
	if err != nil {
		writePutErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toEnvResponse(&env))
}

func (h *Handler) getEnvironment(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	env, err := h.store.GetEnvironment(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toEnvResponse(&env))
}

func (h *Handler) deleteEnvironment(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existed, err := h.store.DeleteEnvironment(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if cerrors.IsFailedPrecondition(err) {
		azurearm.WriteError(w, http.StatusConflict, codeEnvInUse, cerrors.Message(err))
		return
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeDeleteStatus(w, existed)
}

func (h *Handler) listEnvironments(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	writeList(w, r, rp,
		h.store.ListEnvironmentsByResourceGroup, h.store.ListEnvironmentsBySubscription, toEnvResponse)
}

func (h *Handler) serveApp(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceName == "" {
		h.listApps(w, r, rp)
		return
	}

	if strings.EqualFold(rp.SubResource, subResourceRevisions) {
		h.serveRevision(w, r, rp)
		return
	}

	if strings.EqualFold(rp.SubResource, actionListSecrets) && rp.SubResourceName == "" {
		h.listAppSecrets(w, r, rp)
		return
	}

	if azurearm.GuardLeaf(w, r, rp, "authConfigs", "sourcecontrols") {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.putApp(w, r, rp)
	case http.MethodPatch:
		h.patchApp(w, r, rp)
	case http.MethodGet:
		h.getApp(w, r, rp)
	case http.MethodDelete:
		h.deleteApp(w, r, rp)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (h *Handler) putApp(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "missing resourceGroups segment")
		return
	}

	var req appRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	in := toAppInput(&req)

	app, created, err := h.store.CreateOrUpdateApp(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, &in)
	if err != nil {
		writeEnvironmentErr(w, err)
		return
	}

	writePut(w, r, rp, created, app.Location, toAppResponse(&app))
}

// patchApp serves ContainerApps.Update, a JSON merge patch.
func (h *Handler) patchApp(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, err := h.store.GetApp(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var patch map[string]any
	if !azurearm.DecodeJSON(w, r, &patch) {
		return
	}

	app, err := h.store.UpdateApp(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName,
		func(cur containerapps.ContainerApp) (*containerapps.AppInput, error) {
			body := toAppResponse(&cur)
			if cfg := body.Properties.Configuration; cfg != nil {
				// A read hides the values, but the stored ones must stay.
				cfg.Secrets = toAppSecrets(cur.Secrets, true)
			}

			var merged appRequest
			if err := applyPatch(body, patch, &merged); err != nil {
				return nil, err
			}

			in := toAppInput(&merged)

			return &in, nil
		})
	if err != nil {
		writeEnvironmentErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toAppResponse(&app))
}

// writeEnvironmentErr maps a rejected write of an app or a job. Its only
// NotFound is the environment it names.
func writeEnvironmentErr(w http.ResponseWriter, err error) {
	if cerrors.IsNotFound(err) {
		azurearm.WriteError(w, http.StatusNotFound, codeEnvNotFound, cerrors.Message(err))
		return
	}

	writePutErr(w, err)
}

// writePutErr maps a rejected create or update. A changed location is ARM's
// InvalidResourceLocation.
func writePutErr(w http.ResponseWriter, err error) {
	if errors.Is(err, containerapps.ErrLocationMismatch) {
		azurearm.WriteError(w, http.StatusConflict, "InvalidResourceLocation", cerrors.Message(err))
		return
	}

	azurearm.WriteCErr(w, err)
}

// listAppSecrets serves POST containerApps/{app}/listSecrets, the only read
// that returns secret values (azurerm_container_app reads them here).
func (h *Handler) listAppSecrets(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	secrets, err := h.store.ListAppSecrets(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeSecrets(w, secrets)
}

func writeSecrets(w http.ResponseWriter, secrets []containerapps.AppSecret) {
	out := toAppSecrets(secrets, true)
	if out == nil {
		out = []appSecret{}
	}

	azurearm.WriteJSON(w, http.StatusOK, listEnvelope[appSecret]{Value: out})
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
}

func (h *Handler) getApp(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	app, err := h.store.GetApp(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toAppResponse(&app))
}

func (h *Handler) deleteApp(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existed, err := h.store.DeleteApp(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeDeleteStatus(w, existed)
}

func (h *Handler) listApps(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	writeList(w, r, rp,
		h.store.ListAppsByResourceGroup, h.store.ListAppsBySubscription, toAppResponse)
}

// serveRevision dispatches the container-app revision sub-resource:
//
//	GET  .../revisions               → list
//	GET  .../revisions/{rev}          → get
//	POST .../revisions/{rev}/{action} → activate | deactivate | restart
func (h *Handler) serveRevision(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	// revisions/{r}/{action} is the deepest revision route.
	if azurearm.TooDeep(w, r, rp, revisionActionDepth) {
		return
	}

	if rp.SubResourceName == "" {
		h.listRevisions(w, r, rp)
		return
	}

	if rp.SubResourceAction != "" {
		h.revisionAction(w, r, rp)
		return
	}

	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	rev, err := h.store.GetRevision(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toRevisionResponse(rp, &rev))
}

func (h *Handler) listRevisions(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	revs, err := h.store.ListRevisions(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := listEnvelope[revisionResponse]{Value: make([]revisionResponse, 0, len(revs))}
	for i := range revs {
		out.Value = append(out.Value, toRevisionResponse(rp, &revs[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// revisionAction runs a POST activate/deactivate/restart on a revision. Each is
// synchronous in armappcontainers and returns an empty body, so a 200 with no
// content terminates the SDK call.
func (h *Handler) revisionAction(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	var err error

	switch strings.ToLower(rp.SubResourceAction) {
	case actionActivate:
		err = h.store.ActivateRevision(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
	case actionDeactivate:
		err = h.store.DeactivateRevision(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
	case actionRestart:
		err = h.store.RestartRevision(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
	default:
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", "unknown revision action")
		return
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// writeList serves a collection GET for either resource type: it dispatches to
// the resource-group or subscription lister based on the parsed path, projects
// each stored record to its wire shape, and writes the {value:[...]} envelope.
// A single generic implementation keeps the environment and container-app list
// paths from duplicating the same dispatch-and-project scaffolding.
func writeList[T, R any](
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath,
	byRG func(context.Context, string, string) ([]T, error),
	bySub func(context.Context, string) ([]T, error),
	project func(*T) R,
) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	var (
		items []T
		err   error
	)

	if rp.ResourceGroup != "" {
		items, err = byRG(r.Context(), rp.Subscription, rp.ResourceGroup)
	} else {
		items, err = bySub(r.Context(), rp.Subscription)
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := listEnvelope[R]{Value: make([]R, 0, len(items))}
	for i := range items {
		out.Value = append(out.Value, project(&items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// writePut answers a createOrUpdate: 200 for a replace, and 201 with the URL of
// the finished operation for a create.
func writePut(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, created bool, location string, body any) {
	if !created {
		azurearm.WriteJSON(w, http.StatusOK, body)
		return
	}

	location = strings.ToLower(strings.ReplaceAll(location, " ", ""))
	if location == "" {
		location = defaultLocation
	}

	w.Header().Set("Azure-AsyncOperation",
		azurearm.OperationStatusURL(r, rp.Subscription, providerName, location, idgen.UUID()))
	w.Header().Set("Retry-After", "0")
	azurearm.WriteJSON(w, http.StatusCreated, body)
}

// serveOperationStatus answers the poll of a create. The work was done before
// the create replied, so it always reports Succeeded.
func serveOperationStatus(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]string{
		"id":     r.URL.Path,
		"name":   rp.SubResourceName,
		"status": "Succeeded",
	})
}

// writeDeleteStatus emits the ARM idempotent-delete status: 200 when a resource
// was deleted, 204 when it was already absent. The armappcontainers BeginDelete
// poller accepts both and terminates immediately.
func writeDeleteStatus(w http.ResponseWriter, existed bool) {
	if existed {
		w.WriteHeader(http.StatusOK)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
