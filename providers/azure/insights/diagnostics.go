package insights

import (
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// maxDiagnosticSettings is how many diagnostic settings one resource can have.
const maxDiagnosticSettings = 5

// DiagnosticSetting is one diagnostic setting on one resource.
type DiagnosticSetting struct {
	ResourceURI string         `json:"resourceUri"`
	Name        string         `json:"name"`
	Properties  map[string]any `json:"properties"`
}

// sinkFields are the destination fields of a diagnostic setting.
const fieldEventHubRule = "eventHubAuthorizationRuleId"

func sinkFields() []string {
	return append(resourceSinkFields(), "marketplacePartnerId")
}

// resourceSinkFields are the destination fields that name ARM resources.
func resourceSinkFields() []string {
	return []string{"workspaceId", "storageAccountId", fieldEventHubRule}
}

// NormalizeURI returns uri with exactly one leading slash and no trailing one.
func NormalizeURI(uri string) string {
	return "/" + strings.Trim(uri, "/")
}

func diagKey(uri, name string) string {
	return strings.ToLower(NormalizeURI(uri)) + "|" + strings.ToLower(name)
}

// DestinationIDs returns the resource ids a diagnostic setting sends to that
// name ARM resources (workspace, storage account, event hub rule).
func DestinationIDs(props map[string]any) []string {
	var out []string

	for _, f := range resourceSinkFields() {
		if v := str(props, f); v != "" {
			out = append(out, v)
		}
	}

	return out
}

// PutDiagnosticSetting validates and stores a diagnostic setting on uri. It
// reports whether the setting is new.
func (m *Mock) PutDiagnosticSetting(uri, name string, props map[string]any) (*DiagnosticSetting, bool, error) {
	uri = NormalizeURI(uri)

	if props == nil {
		props = map[string]any{}
	}

	if len(sinks(props)) == 0 {
		return nil, false, badRequest("At least one destination (workspaceId, storageAccountId, eventHubAuthorizationRuleId " +
			"or marketplacePartnerId) must be set.")
	}

	for _, id := range DestinationIDs(props) {
		if !wellFormedID(id) {
			return nil, false, cerrors.Newf(cerrors.InvalidArgument, "The destination '%s' is not a valid resource id.", id)
		}
	}

	cats, known := Categories(uri)
	if known {
		if err := validateCategories(cats, props); err != nil {
			return nil, false, err
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	_, existed := m.diagnostics.Get(diagKey(uri, name))
	others := m.ListDiagnosticSettings(uri)

	if !existed && len(others) >= maxDiagnosticSettings {
		return nil, false, badRequest("Resource '%s' already has the maximum of %d diagnostic settings.", uri, maxDiagnosticSettings)
	}

	if err := sinkConflict(uri, name, props, others, cats); err != nil {
		return nil, false, err
	}

	ds := &DiagnosticSetting{ResourceURI: uri, Name: name, Properties: props}
	m.diagnostics.Set(diagKey(uri, name), ds)

	return ds, !existed, nil
}

// wellFormedID reports whether id is a subscription-scoped provider resource
// id (/subscriptions/{sub}/.../providers/{ns}/{type}/{name}).
func wellFormedID(id string) bool {
	return strings.HasPrefix(strings.ToLower(NormalizeURI(id)), "/subscriptions/") && resourceTypeOf(id) != ""
}

// GetDiagnosticSetting returns the named setting on uri.
func (m *Mock) GetDiagnosticSetting(uri, name string) (*DiagnosticSetting, bool) {
	return m.diagnostics.Get(diagKey(uri, name))
}

// DeleteDiagnosticSetting removes the named setting, reporting whether it existed.
func (m *Mock) DeleteDiagnosticSetting(uri, name string) bool {
	return m.diagnostics.Delete(diagKey(uri, name))
}

// ListDiagnosticSettings returns uri's settings sorted by name.
func (m *Mock) ListDiagnosticSettings(uri string) []*DiagnosticSetting {
	prefix := strings.ToLower(NormalizeURI(uri)) + "|"

	var out []*DiagnosticSetting

	for k, ds := range m.diagnostics.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, ds)
		}
	}

	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })

	return out
}

func (m *Mock) purgeDiagnostics(sub, rg string) {
	for k, ds := range m.diagnostics.All() {
		if scope.IDInResourceGroup(ds.ResourceURI, sub, rg) {
			m.diagnostics.Delete(k)
		}
	}
}

// MoveDiagnostics re-keys the settings of a moved resource, and of anything
// nested under it, onto the resource's new id.
func (m *Mock) MoveDiagnostics(mv scope.Move) {
	for k, ds := range m.diagnostics.All() {
		moved, ok := mv.Apply(ds.ResourceURI)
		if !ok || moved == ds.ResourceURI {
			continue
		}

		m.diagnostics.Delete(k)
		m.diagnostics.Set(diagKey(moved, ds.Name), &DiagnosticSetting{ResourceURI: moved, Name: ds.Name, Properties: ds.Properties})
	}
}

func validateCategories(cats []Category, props map[string]any) error {
	for _, raw := range list(props, "logs") {
		entry, _ := raw.(map[string]any)

		if c := str(entry, "category"); c != "" && !findCategory(cats, c, CategoryLogs) {
			return badRequest("Category '%s' is not supported.", c)
		}

		if g := str(entry, "categoryGroup"); g != "" && len(expandGroup(cats, g)) == 0 {
			return badRequest("Category group '%s' is not supported.", g)
		}
	}

	for _, raw := range list(props, "metrics") {
		entry, _ := raw.(map[string]any)

		if c := str(entry, "category"); c != "" && !findCategory(cats, c, CategoryMetrics) {
			return badRequest("Category '%s' is not supported.", c)
		}
	}

	return nil
}

// sinks returns the destinations a setting names; an event hub destination
// carries its hub name after a "|".
func sinks(props map[string]any) []string {
	var out []string

	for _, f := range sinkFields() {
		v := str(props, f)
		if v == "" {
			continue
		}

		if f == fieldEventHubRule {
			v += "|" + str(props, "eventHubName")
		}

		out = append(out, v)
	}

	return out
}

// enabledCategories returns the category names a setting sends, with category
// groups expanded through the catalog. For an uncataloged type a group stands
// for itself.
func enabledCategories(props map[string]any, cats []Category) map[string]string {
	out := map[string]string{}

	for _, key := range []string{"logs", "metrics"} {
		for _, raw := range list(props, key) {
			entry, _ := raw.(map[string]any)
			if on, _ := entry["enabled"].(bool); !on {
				continue
			}

			if c := str(entry, "category"); c != "" {
				out[strings.ToLower(c)] = c
			}

			addGroup(out, str(entry, "categoryGroup"), cats)
		}
	}

	return out
}

func addGroup(out map[string]string, group string, cats []Category) {
	if group == "" {
		return
	}

	names := expandGroup(cats, group)
	if len(names) == 0 {
		names = []string{group}
	}

	for _, n := range names {
		out[strings.ToLower(n)] = n
	}
}

// sinkConflict rejects a setting that sends a category to a destination another
// setting on the same resource already sends that category to.
func sinkConflict(uri, name string, props map[string]any, others []*DiagnosticSetting, cats []Category) error {
	mine := sinks(props)
	myCats := enabledCategories(props, cats)

	for _, o := range others {
		if strings.EqualFold(o.Name, name) {
			continue
		}

		theirCats := enabledCategories(o.Properties, cats)

		for _, s := range sinks(o.Properties) {
			if !contains(mine, s) {
				continue
			}

			id, _, _ := strings.Cut(s, "|")

			for k, c := range myCats {
				if _, ok := theirCats[k]; ok {
					return badRequest("Data sink '%s' is already used in diagnostic setting '%s' for category '%s' for resource '%s'. "+
						"Data sinks can't be reused in different settings on the same category for the same resource.",
						id, o.Name, c, uri)
				}
			}
		}
	}

	return nil
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(s, v) {
			return true
		}
	}

	return false
}
