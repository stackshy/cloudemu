package monitor

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	insightsprov "github.com/stackshy/cloudemu/v2/providers/azure/insights"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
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
// URI (a VM, a workspace, a storage account). Settings live in the insights
// store, which validates them.
type DiagnosticSettingsHandler struct {
	store  *insightsprov.Mock
	router http.Handler
}

// NewDiagnosticSettingsHandler returns a diagnostic-settings handler over
// store. A nil store gives the handler a private one.
func NewDiagnosticSettingsHandler(store *insightsprov.Mock) *DiagnosticSettingsHandler {
	if store == nil {
		store = insightsprov.New(nil)
	}

	return &DiagnosticSettingsHandler{store: store}
}

// SetRouter installs the ARM router used to confirm that the target resource
// and the destinations of a setting exist.
func (h *DiagnosticSettingsHandler) SetRouter(router http.Handler) {
	h.router = router
}

// PurgeResourceGroup is a no-op: the insights store drops the settings in a
// group when the monitor handler purges it.
func (*DiagnosticSettingsHandler) PurgeResourceGroup(context.Context, string, string) error {
	return nil
}

// MoveTree moves the diagnostic settings of a resource that moved to another
// resource group, and of anything nested under it, into the new group
// (resourcegroups.IDRekeyer).
func (h *DiagnosticSettingsHandler) MoveTree(mv scope.Move) {
	h.store.MoveDiagnostics(mv)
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
		return insightsprov.NormalizeURI(path), ""
	}

	return insightsprov.NormalizeURI(path[:i]), strings.Trim(path[i+len(suffix):], "/")
}

func (h *DiagnosticSettingsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(strings.ToLower(r.URL.Path), diagCatSuffix) {
		serveCategories(w, r)
		return
	}

	uri, name := splitPath(r.URL.Path, diagSuffix)

	if name == "" {
		if r.Method != http.MethodGet {
			azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
			return
		}

		h.list(w, uri)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.put(w, r, uri, name)
	case http.MethodGet:
		h.get(w, uri, name)
	case http.MethodDelete:
		h.delete(w, uri, name)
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

	for _, dest := range insightsprov.DestinationIDs(req.Properties) {
		if resourceMissing(r, h.router, dest) {
			writeErr(w, cerrors.Newf(cerrors.InvalidArgument, "The destination resource '%s' was not found.", dest))
			return
		}
	}

	ds, _, err := h.store.PutDiagnosticSetting(uri, name, req.Properties)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, diagJSON(ds))
}

func (h *DiagnosticSettingsHandler) get(w http.ResponseWriter, uri, name string) {
	ds, ok := h.store.GetDiagnosticSetting(uri, name)
	if !ok {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", "The diagnostic setting '"+name+"' doesn't exist.")
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, diagJSON(ds))
}

func (h *DiagnosticSettingsHandler) delete(w http.ResponseWriter, uri, name string) {
	// Azure DELETE is idempotent: a missing diagnosticSetting returns 204.
	if !h.store.DeleteDiagnosticSetting(uri, name) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *DiagnosticSettingsHandler) list(w http.ResponseWriter, uri string) {
	all := h.store.ListDiagnosticSettings(uri)

	value := make([]extensionJSON, 0, len(all))
	for _, ds := range all {
		value = append(value, diagJSON(ds))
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

func diagJSON(ds *insightsprov.DiagnosticSetting) extensionJSON {
	return extensionJSON{
		ID:         ds.ResourceURI + "/providers/microsoft.insights/diagnosticSettings/" + ds.Name,
		Name:       ds.Name,
		Type:       diagType,
		Properties: ds.Properties,
	}
}

// serveCategories answers Diagnostic Settings Category - List and Get.
func serveCategories(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	uri, name := splitPath(r.URL.Path, diagCatSuffix)
	cats, _ := insightsprov.Categories(uri)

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

func categoryJSON(uri string, c insightsprov.Category) extensionJSON {
	return extensionJSON{
		ID:         uri + "/providers/microsoft.insights/diagnosticSettingsCategories/" + c.Name,
		Name:       c.Name,
		Type:       diagCatType,
		Properties: categoryProps{CategoryType: c.Type, CategoryGroups: c.Groups},
	}
}
