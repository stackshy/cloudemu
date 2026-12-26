package monitor

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	insightsdriver "github.com/stackshy/cloudemu/v2/services/insights/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	diagSuffix    = "/providers/microsoft.insights/diagnosticsettings"
	diagCatSuffix = "/providers/microsoft.insights/diagnosticsettingscategories"
	diagType      = "Microsoft.Insights/diagnosticSettings"
	diagCatType   = "Microsoft.Insights/diagnosticSettingsCategories"
)

// DiagnosticSettingsHandler serves microsoft.insights/diagnosticSettings and
// diagnosticSettingsCategories, extension resources that hang off any resource
// URI (a VM, a workspace, a storage account).
type DiagnosticSettingsHandler struct {
	settings insightsdriver.DiagnosticSettings
	router   http.Handler
}

// NewDiagnosticSettingsHandler returns a diagnostic-settings handler over d.
func NewDiagnosticSettingsHandler(d insightsdriver.DiagnosticSettings) *DiagnosticSettingsHandler {
	return &DiagnosticSettingsHandler{settings: d}
}

// SetRouter installs the ARM router used to confirm that the target resource
// and the destinations of a setting exist.
func (h *DiagnosticSettingsHandler) SetRouter(router http.Handler) {
	h.router = router
}

// PurgeResourceGroup is a no-op: the insights driver drops the settings in a
// group when the monitor handler purges it.
func (*DiagnosticSettingsHandler) PurgeResourceGroup(context.Context, string, string) error {
	return nil
}

// diagnosticMover is the optional driver capability MoveTree uses.
// *providers/azure/insights.Mock implements it.
type diagnosticMover interface {
	MoveDiagnostics(mv scope.Move)
}

// MoveTree moves the diagnostic settings of a resource that moved to another
// resource group, and of anything nested under it, into the new group
// (resourcegroups.IDRekeyer).
func (h *DiagnosticSettingsHandler) MoveTree(mv scope.Move) {
	if m, ok := h.settings.(diagnosticMover); ok {
		m.MoveDiagnostics(mv)
	}
}

// Matches reports whether the handler serves r.
func (h *DiagnosticSettingsHandler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts any path whose (lowercased) form carries the
// diagnosticSettings or diagnosticSettingsCategories segment.
func (*DiagnosticSettingsHandler) claims(r *http.Request) bool {
	p := strings.ToLower(r.URL.Path)

	return strings.Contains(p, diagSuffix)
}

// Routes declares the ARM resource types the handler serves.
func (h *DiagnosticSettingsHandler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, "diagnosticSettings", "diagnosticSettingsCategories")
}

// splitPath returns the target resource URI and the (possibly empty) name
// after suffix.
func splitPath(path, suffix string) (uri, name string) {
	i := strings.Index(strings.ToLower(path), suffix)
	if i < 0 {
		return insightsdriver.NormalizeURI(path), ""
	}

	return insightsdriver.NormalizeURI(path[:i]), strings.Trim(path[i+len(suffix):], "/")
}

func (h *DiagnosticSettingsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(strings.ToLower(r.URL.Path), diagCatSuffix) {
		h.serveCategories(w, r)
		return
	}

	uri, name := splitPath(r.URL.Path, diagSuffix)

	if name == "" {
		if r.Method != http.MethodGet {
			azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
			return
		}

		h.list(w, r, uri)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.put(w, r, uri, name)
	case http.MethodGet:
		h.get(w, r, uri, name)
	case http.MethodDelete:
		h.delete(w, r, uri, name)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

// diagRequest is the inbound body; only properties are meaningful.
type diagRequest struct {
	Properties map[string]any `json:"properties"`
}

func (h *DiagnosticSettingsHandler) put(w http.ResponseWriter, r *http.Request, uri, name string) {
	var req diagRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	if resourceMissing(r, h.router, uri) {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", "The Resource '"+uri+"' was not found.")
		return
	}

	for _, dest := range insightsdriver.DestinationIDs(req.Properties) {
		if resourceMissing(r, h.router, dest) {
			writeErr(w, cerrors.Newf(cerrors.InvalidArgument, "The destination resource '%s' was not found.", dest))
			return
		}
	}

	ds, _, err := h.settings.CreateOrUpdateDiagnosticSetting(r.Context(), uri, name, req.Properties)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, diagJSON(ds))
}

func (h *DiagnosticSettingsHandler) get(w http.ResponseWriter, r *http.Request, uri, name string) {
	ds, err := h.settings.GetDiagnosticSetting(r.Context(), uri, name)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, diagJSON(ds))
}

func (h *DiagnosticSettingsHandler) delete(w http.ResponseWriter, r *http.Request, uri, name string) {
	existed, err := h.settings.DeleteDiagnosticSetting(r.Context(), uri, name)
	if err != nil {
		writeErr(w, err)
		return
	}

	// Azure DELETE is idempotent: a missing diagnosticSetting returns 204.
	if !existed {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *DiagnosticSettingsHandler) list(w http.ResponseWriter, r *http.Request, uri string) {
	all, err := h.settings.ListDiagnosticSettings(r.Context(), uri)
	if err != nil {
		writeErr(w, err)
		return
	}

	value := make([]extensionJSON, 0, len(all))
	for i := range all {
		value = append(value, diagJSON(&all[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, listJSON[extensionJSON]{Value: value})
}

// extensionJSON is the envelope of an extension resource (a diagnostic
// setting, a category, a metric namespace).
type extensionJSON struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Type           string `json:"type"`
	Classification string `json:"classification,omitempty"`
	Properties     any    `json:"properties"`
}

// listJSON is the ARM list envelope.
type listJSON[T any] struct {
	Value []T `json:"value"`
}

func diagJSON(ds *insightsdriver.DiagnosticSetting) extensionJSON {
	return extensionJSON{
		ID:         ds.ResourceURI + "/providers/microsoft.insights/diagnosticSettings/" + ds.Name,
		Name:       ds.Name,
		Type:       diagType,
		Properties: ds.Properties,
	}
}

// serveCategories answers Diagnostic Settings Category - List and Get.
func (h *DiagnosticSettingsHandler) serveCategories(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	uri, name := splitPath(r.URL.Path, diagCatSuffix)

	cats, err := h.settings.ListDiagnosticSettingsCategories(r.Context(), uri)
	if err != nil {
		writeErr(w, err)
		return
	}

	if name == "" {
		value := make([]extensionJSON, 0, len(cats))
		for _, c := range cats {
			value = append(value, categoryJSON(uri, c))
		}

		azurearm.WriteJSON(w, http.StatusOK, listJSON[extensionJSON]{Value: value})

		return
	}

	for _, c := range cats {
		if strings.EqualFold(c.Name, name) {
			azurearm.WriteJSON(w, http.StatusOK, categoryJSON(uri, c))
			return
		}
	}

	azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", "The diagnostic settings category '"+name+"' doesn't exist.")
}

// categoryProps is a diagnostic settings category's properties.
type categoryProps struct {
	CategoryType   string   `json:"categoryType"`
	CategoryGroups []string `json:"categoryGroups"`
}

func categoryJSON(uri string, c insightsdriver.DiagnosticSettingsCategory) extensionJSON {
	return extensionJSON{
		ID:         uri + "/providers/microsoft.insights/diagnosticSettingsCategories/" + c.Name,
		Name:       c.Name,
		Type:       diagCatType,
		Properties: categoryProps{CategoryType: c.Type, CategoryGroups: c.Groups},
	}
}
