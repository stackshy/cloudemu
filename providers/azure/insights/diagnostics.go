package insights

import (
	"context"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/insights/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ scope.ExtensionMember = (*Mock)(nil)

// maxDiagnosticSettings is how many diagnostic settings one resource can have.
const maxDiagnosticSettings = 5

// sinkFields are the destination fields of a diagnostic setting.
func sinkFields() []string {
	return []string{"workspaceId", "storageAccountId", driver.FieldEventHubRule, "marketplacePartnerId"}
}

func diagKey(uri, name string) string {
	return strings.ToLower(driver.NormalizeURI(uri)) + "|" + strings.ToLower(name)
}

// CreateOrUpdateDiagnosticSetting validates and stores a diagnostic setting on
// uri. It reports whether the setting is new.
func (m *Mock) CreateOrUpdateDiagnosticSetting(
	_ context.Context, uri, name string, properties map[string]any,
) (*driver.DiagnosticSetting, bool, error) {
	uri = driver.NormalizeURI(uri)

	props, _ := memstore.CloneTree(properties).(map[string]any)
	if props == nil {
		props = map[string]any{}
	}

	if len(sinks(props)) == 0 {
		return nil, false, badRequest("At least one destination (workspaceId, storageAccountId, eventHubAuthorizationRuleId " +
			"or marketplacePartnerId) must be set.")
	}

	for _, id := range driver.DestinationIDs(props) {
		if !wellFormedID(id) {
			return nil, false, cerrors.Newf(cerrors.InvalidArgument, "The destination '%s' is not a valid resource id.", id)
		}
	}

	cats, known := categories(uri)
	if known {
		if err := validateCategories(cats, props); err != nil {
			return nil, false, err
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	_, existed := m.diagnostics.Get(diagKey(uri, name))
	others := m.settingsOf(uri)

	if !existed && len(others) >= maxDiagnosticSettings {
		return nil, false, badRequest("Resource '%s' already has the maximum of %d diagnostic settings.", uri, maxDiagnosticSettings)
	}

	if err := sinkConflict(uri, name, props, others, cats); err != nil {
		return nil, false, err
	}

	ds := driver.DiagnosticSetting{ResourceURI: uri, Name: name, Properties: props}
	m.diagnostics.Set(diagKey(uri, name), ds)

	out := ds.Clone()

	return &out, !existed, nil
}

// wellFormedID reports whether id is a subscription-scoped provider resource
// id (/subscriptions/{sub}/.../providers/{ns}/{type}/{name}).
func wellFormedID(id string) bool {
	return strings.HasPrefix(strings.ToLower(driver.NormalizeURI(id)), "/subscriptions/") && resourceTypeOf(id) != ""
}

// GetDiagnosticSetting returns the named setting on uri.
func (m *Mock) GetDiagnosticSetting(_ context.Context, uri, name string) (*driver.DiagnosticSetting, error) {
	ds, ok := m.diagnostics.Get(diagKey(uri, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "The diagnostic setting '%s' doesn't exist.", name)
	}

	out := ds.Clone()

	return &out, nil
}

// DeleteDiagnosticSetting removes the named setting, reporting whether it existed.
func (m *Mock) DeleteDiagnosticSetting(ctx context.Context, uri, name string) (_ bool, err error) {
	defer m.Extensions().DeletedID(ctx, &err, driver.NormalizeURI(uri)+"/providers/Microsoft.Insights/diagnosticSettings/"+name)

	return m.diagnostics.Delete(diagKey(uri, name)), nil
}

// ListDiagnosticSettings returns uri's settings sorted by name.
func (m *Mock) ListDiagnosticSettings(_ context.Context, uri string) ([]driver.DiagnosticSetting, error) {
	stored := m.settingsOf(uri)

	out := make([]driver.DiagnosticSetting, 0, len(stored))
	for _, ds := range stored {
		out = append(out, ds.Clone())
	}

	return out, nil
}

// settingsOf returns the stored settings of uri, sorted by name: read only.
func (m *Mock) settingsOf(uri string) []driver.DiagnosticSetting {
	prefix := strings.ToLower(driver.NormalizeURI(uri)) + "|"

	var out []driver.DiagnosticSetting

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

// PurgeTree deletes the diagnostic settings of a deleted resource and of what
// is under it.
//
//cloudemu:nointercept part of the delete of a resource, not a diagnostic settings operation
func (m *Mock) PurgeTree(_ context.Context, armID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, ds := range m.diagnostics.All() {
		if scope.IDAtOrBelow(ds.ResourceURI, armID) {
			m.diagnostics.Delete(k)
		}
	}

	return nil
}

// MoveTree moves the diagnostic settings of a resource that moved, as Azure does.
//
//cloudemu:nointercept part of a resource move, not a diagnostic settings operation
func (m *Mock) MoveTree(_ context.Context, mv scope.Move) error {
	m.MoveDiagnostics(mv)

	return nil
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
		m.diagnostics.Set(diagKey(moved, ds.Name), driver.DiagnosticSetting{ResourceURI: moved, Name: ds.Name, Properties: ds.Properties})
	}
}

func validateCategories(cats []driver.DiagnosticSettingsCategory, props map[string]any) error {
	for _, raw := range list(props, "logs") {
		entry, _ := raw.(map[string]any)

		if c := str(entry, "category"); c != "" && !findCategory(cats, c, driver.CategoryLogs) {
			return badRequest("Category '%s' is not supported.", c)
		}

		if g := str(entry, "categoryGroup"); g != "" && len(expandGroup(cats, g)) == 0 {
			return badRequest("Category group '%s' is not supported.", g)
		}
	}

	for _, raw := range list(props, "metrics") {
		entry, _ := raw.(map[string]any)

		if c := str(entry, "category"); c != "" && !findCategory(cats, c, driver.CategoryMetrics) {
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

		if f == driver.FieldEventHubRule {
			v += "|" + str(props, "eventHubName")
		}

		out = append(out, v)
	}

	return out
}

// enabledCategories returns the category names a setting sends, with category
// groups expanded through the catalog. For an uncataloged type a group stands
// for itself.
func enabledCategories(props map[string]any, cats []driver.DiagnosticSettingsCategory) map[string]string {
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

func addGroup(out map[string]string, group string, cats []driver.DiagnosticSettingsCategory) {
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
func sinkConflict(
	uri, name string, props map[string]any, others []driver.DiagnosticSetting, cats []driver.DiagnosticSettingsCategory,
) error {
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
