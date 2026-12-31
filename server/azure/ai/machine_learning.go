// This file serves Microsoft.MachineLearningServices (Azure ML) ARM requests.
//
// Coverage (Microsoft.MachineLearningServices):
//
//	workspaces                              CRUD, list by RG / subscription
//	workspaces/{w}/computes[/{c}[/start|stop|restart]]
//	workspaces/{w}/{online,batch}Endpoints[/{e}[/deployments[/{d}]]]
//	workspaces/{w}/jobs[/{j}[/cancel]]
//	workspaces/{w}/{models,data,environments,components,featuresets}[/{n}[/versions[/{v}]]]
//	workspaces/{w}/datastores[/{d}]
//	workspaces/{w}/connections[/{c}]
//	workspaces/{w}/schedules[/{s}]
//	registries[/{r}]
//
// AML paths nest deeper than the shared azurearm.ParsePath captures, so this
// handler parses the trailing segments itself.
package ai

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mldriver "github.com/stackshy/cloudemu/v2/services/azureai/driver"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
)

const mlProvider = "Microsoft.MachineLearningServices"

// Workspace-child path-segment lengths (p.rest), e.g.
// workspaces/{w}/{coll}/{name}/{sub}/{subName}.
const (
	mlLenWorkspace  = 2 // workspaces/{w}
	mlLenCollection = 3 // .../{coll}
	mlLenChild      = 4 // .../{coll}/{name}
	mlLenSub        = 5 // .../{coll}/{name}/{sub}

	// childMaxDepth is the deepest Cognitive Services account route:
	// accounts/{a}/{child}/{name}.
	childMaxDepth = 3

	// ML workspace collections and the nested segments below an item.
	collComputes    = "computes"
	collJobs        = "jobs"
	collDatastores  = "datastores"
	collConnections = "connections"
	collSchedules   = "schedules"
	subCancel       = "cancel"
	subVersions     = "versions"
	actStart        = "start"
	actStop         = "stop"
	actRestart      = "restart"

	// Top-level ML resource types.
	typeWorkspaces = "workspaces"
	typeRegistries = "registries"

	skuKey  = "sku"
	tierKey = "tier"
)

// Endpoint collection names and the batch-kind label.
const (
	collOnlineEndpoints = "onlineEndpoints"
	collBatchEndpoints  = "batchEndpoints"
	kindBatch           = "batch"
)

// assetTypes are the workspace versioned-asset collections.
//
//nolint:gochecknoglobals // immutable routing set
var assetTypes = map[string]bool{
	"models": true, "data": true, "environments": true, "components": true, "featuresets": true,
}

// mlSegments gives each type and action segment of a path the casing the
// routes match on. ARM compares them without regard to case.
//
//nolint:gochecknoglobals // immutable routing set
var mlSegments = func() map[string]string {
	segs := map[string]string{}
	for _, s := range []string{
		typeWorkspaces, typeRegistries, collComputes, collOnlineEndpoints, collBatchEndpoints, collJobs,
		collDatastores, collConnections, collSchedules, collDeployments, subCancel, subVersions, actStart, actStop, actRestart,
	} {
		segs[strings.ToLower(s)] = s
	}

	for s := range assetTypes {
		segs[s] = s
	}

	return segs
}()

// MachineLearningHandler serves Microsoft.MachineLearningServices ARM requests.
type MachineLearningHandler struct {
	svc mldriver.MachineLearning
}

// NewMachineLearning returns a handler backed by svc.
func NewMachineLearning(svc mldriver.MachineLearning) *MachineLearningHandler {
	return &MachineLearningHandler{svc: svc}
}

// mlPath is a parsed Azure ML ARM path.
type mlPath struct {
	subscription  string
	resourceGroup string
	rest          []string // segments after the provider name
}

// parseMLPath splits an ARM URL, returning the subscription, optional resource
// group, and the resource segments after Microsoft.MachineLearningServices.
func parseMLPath(urlPath string) (mlPath, bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(parts) < 2 || parts[0] != "subscriptions" {
		return mlPath{}, false
	}

	p := mlPath{subscription: parts[1]}
	i := 2

	if i+1 < len(parts) && strings.EqualFold(parts[i], "resourceGroups") {
		p.resourceGroup = parts[i+1]
		i += 2
	}

	if i+1 >= len(parts) || parts[i] != "providers" || !strings.EqualFold(parts[i+1], mlProvider) {
		return mlPath{}, false
	}

	p.rest = parts[i+2:]
	// Types and names alternate; names keep their casing.
	for j := 0; j < len(p.rest); j += 2 {
		if s, ok := mlSegments[strings.ToLower(p.rest[j])]; ok {
			p.rest[j] = s
		}
	}

	return p, true
}

// claims accepts Microsoft.MachineLearningServices ARM paths.
func (*MachineLearningHandler) claims(r *http.Request) bool {
	p, ok := parseMLPath(r.URL.Path)

	return ok && len(p.rest) >= 1
}

// Routes declares every resource type of the Machine Learning namespace.
func (h *MachineLearningHandler) Routes() []server.Route {
	return server.WithCodec(azurearm.ARM, []server.Route{
		{
			Service: mlProvider, Match: server.Match{ARM: &server.ARMType{Namespace: mlProvider}}, Owns: h.claims,
			APIVersion: server.APIVersionDated,
		},
	})
}

// ServeHTTP routes by the top-level resource type.
func (h *MachineLearningHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p, ok := parseMLPath(r.URL.Path)
	if !ok || len(p.rest) == 0 {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))

		return
	}

	switch p.rest[0] {
	case typeWorkspaces:
		h.serveWorkspaces(w, r, &p)
	case typeRegistries:
		h.serveRegistries(w, r, &p)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, "unsupported resource: "+p.rest[0]))
	}
}

func writeMLMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
}

// --- Workspaces ---

func mlWorkspaceJSON(w *mldriver.MLWorkspace) map[string]any {
	out := map[string]any{
		"id": w.ID, "name": w.Name, "type": mlProvider + "/workspaces",
		"location": w.Location, "kind": w.Kind, "tags": w.Tags,
		skuKey: map[string]any{"name": w.SKUName, tierKey: w.SKUTier},
		"properties": map[string]any{
			"friendlyName": w.FriendlyName, "description": w.Description,
			"discoveryUrl": w.DiscoveryURL, "provisioningState": w.ProvisioningState,
		},
	}

	if w.Identity != nil {
		out["identity"] = w.Identity
	}

	return out
}

func (h *MachineLearningHandler) serveWorkspaces(w http.ResponseWriter, r *http.Request, p *mlPath) {
	// Collection: list by RG or subscription.
	if len(p.rest) == 1 {
		if r.Method != http.MethodGet {
			writeMLMethodNotAllowed(w)

			return
		}

		h.listWorkspaces(w, r, p)

		return
	}

	wsName := p.rest[1]

	// Nested child resources.
	if len(p.rest) > mlLenWorkspace {
		h.serveWorkspaceChild(w, r, p, wsName)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createWorkspace(w, r, p, wsName)
	case http.MethodGet:
		h.getWorkspace(w, r, p, wsName)
	case http.MethodPatch:
		h.patchWorkspace(w, r, p, wsName)
	case http.MethodDelete:
		h.deleteWorkspace(w, r, p, wsName)
	default:
		writeMLMethodNotAllowed(w)
	}
}

func (h *MachineLearningHandler) createWorkspace(w http.ResponseWriter, r *http.Request, p *mlPath, name string) {
	var body struct {
		Location string            `json:"location"`
		Kind     string            `json:"kind"`
		Tags     map[string]string `json:"tags"`
		SKU      struct {
			Name string `json:"name"`
			Tier string `json:"tier"`
		} `json:"sku"`
		Identity   *azureidentity.Identity `json:"identity"`
		Properties struct {
			FriendlyName string `json:"friendlyName"`
			Description  string `json:"description"`
		} `json:"properties"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	ws, err := h.svc.CreateMLWorkspace(r.Context(), mldriver.MLWorkspaceConfig{
		Name: name, ResourceGroup: p.resourceGroup, Location: body.Location, Kind: body.Kind,
		FriendlyName: body.Properties.FriendlyName, Description: body.Properties.Description, Tags: body.Tags,
		SKUName: body.SKU.Name, SKUTier: body.SKU.Tier, Identity: body.Identity,
	})
	writeML(w, mlWorkspaceJSON, ws, err)
}

func (h *MachineLearningHandler) getWorkspace(w http.ResponseWriter, r *http.Request, p *mlPath, name string) {
	ws, err := h.svc.GetMLWorkspace(r.Context(), p.resourceGroup, name)
	writeML(w, mlWorkspaceJSON, ws, err)
}

func (h *MachineLearningHandler) patchWorkspace(w http.ResponseWriter, r *http.Request, p *mlPath, name string) {
	// Pointer fields distinguish "absent" (leave unchanged) from "present", so a
	// PATCH that omits tags never wipes them.
	var body struct {
		Tags *map[string]string `json:"tags"`
		SKU  struct {
			Name *string `json:"name"`
			Tier *string `json:"tier"`
		} `json:"sku"`
		Identity   *azureidentity.Identity `json:"identity"`
		Properties *struct {
			FriendlyName *string `json:"friendlyName"`
			Description  *string `json:"description"`
		} `json:"properties"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	upd := mldriver.MLWorkspaceUpdate{
		Tags: body.Tags, SKUName: body.SKU.Name, SKUTier: body.SKU.Tier, Identity: body.Identity,
	}
	if body.Properties != nil {
		upd.FriendlyName = body.Properties.FriendlyName
		upd.Description = body.Properties.Description
	}

	ws, err := h.svc.UpdateMLWorkspace(r.Context(), p.resourceGroup, name, upd)
	writeML(w, mlWorkspaceJSON, ws, err)
}

func (h *MachineLearningHandler) deleteWorkspace(w http.ResponseWriter, r *http.Request, p *mlPath, name string) {
	if err := h.svc.DeleteMLWorkspace(r.Context(), p.resourceGroup, name); err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{})
}

//nolint:dupl // list-then-map shape mirrors the accounts handler.
func (h *MachineLearningHandler) listWorkspaces(w http.ResponseWriter, r *http.Request, p *mlPath) {
	var (
		wss []mldriver.MLWorkspace
		err error
	)

	if p.resourceGroup == "" {
		wss, err = h.svc.ListMLWorkspaces(r.Context())
	} else {
		wss, err = h.svc.ListMLWorkspacesByResourceGroup(r.Context(), p.resourceGroup)
	}

	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(wss))
	for i := range wss {
		out = append(out, mlWorkspaceJSON(&wss[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{"value": out})
}

// serveWorkspaceChild dispatches the nested workspace collections.
func (h *MachineLearningHandler) serveWorkspaceChild(w http.ResponseWriter, r *http.Request, p *mlPath, ws string) {
	if !mlChildShapeOK(p.rest) {
		rejectMLChild(w, r)
		return
	}

	coll := p.rest[2]

	switch {
	case coll == collComputes:
		h.serveComputes(w, r, p, ws)
	case coll == collOnlineEndpoints || coll == collBatchEndpoints:
		h.serveEndpoints(w, r, p, ws, coll)
	case coll == collJobs:
		h.serveJobs(w, r, p, ws)
	case coll == collDatastores:
		h.serveDatastores(w, r, p, ws)
	case coll == collConnections:
		h.serveConnections(w, r, p, ws)
	case coll == collSchedules:
		h.serveSchedules(w, r, p, ws)
	case assetTypes[coll]:
		h.serveAssets(w, r, p, ws, coll)
	default:
		rejectMLChild(w, r)
	}
}

// --- Registries ---

func registryJSON(r *mldriver.Registry) map[string]any {
	out := map[string]any{
		"id": r.ID, "name": r.Name, "type": mlProvider + "/registries",
		"location": r.Location, "tags": r.Tags,
		"properties": map[string]any{"description": r.Description, "provisioningState": r.ProvisioningState},
	}

	if r.Identity != nil {
		out["identity"] = r.Identity
	}

	return out
}

func (h *MachineLearningHandler) serveRegistries(w http.ResponseWriter, r *http.Request, p *mlPath) {
	if len(p.rest) == 1 {
		if r.Method != http.MethodGet {
			writeMLMethodNotAllowed(w)

			return
		}

		regs, err := h.svc.ListRegistries(r.Context(), p.resourceGroup)
		if err != nil {
			azurearm.WriteCErr(w, err)

			return
		}

		out := make([]map[string]any, 0, len(regs))
		for i := range regs {
			out = append(out, registryJSON(&regs[i]))
		}

		azurearm.WriteJSON(w, http.StatusOK, map[string]any{"value": out})

		return
	}

	// Registries route no children, so a nested path never reaches the
	// registry itself.
	if len(p.rest) > mlLenWorkspace {
		rejectMLChild(w, r)
		return
	}

	name := p.rest[1]

	switch r.Method {
	case http.MethodPut:
		var body struct {
			Location   string                  `json:"location"`
			Tags       map[string]string       `json:"tags"`
			Identity   *azureidentity.Identity `json:"identity"`
			Properties struct {
				Description string `json:"description"`
			} `json:"properties"`
		}

		if !azurearm.DecodeJSON(w, r, &body) {
			return
		}

		reg, err := h.svc.CreateRegistry(r.Context(), mldriver.RegistryConfig{
			Name: name, ResourceGroup: p.resourceGroup, Location: body.Location,
			Description: body.Properties.Description, Tags: body.Tags, Identity: body.Identity,
		})
		writeML(w, registryJSON, reg, err)
	case http.MethodGet:
		reg, err := h.svc.GetRegistry(r.Context(), p.resourceGroup, name)
		writeML(w, registryJSON, reg, err)
	case http.MethodDelete:
		if err := h.svc.DeleteRegistry(r.Context(), p.resourceGroup, name); err != nil {
			azurearm.WriteCErr(w, err)

			return
		}

		azurearm.WriteJSON(w, http.StatusOK, map[string]any{})
	default:
		writeMLMethodNotAllowed(w)
	}
}

// writeML writes a created/fetched resource or maps the error.
func writeML[T any](w http.ResponseWriter, toJSON func(*T) map[string]any, res *T, err error) {
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toJSON(res))
}
