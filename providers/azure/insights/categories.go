package insights

import "strings"

// Category types and groups of diagnostic settings categories.
const (
	CategoryLogs    = "Logs"
	CategoryMetrics = "Metrics"
	GroupAllLogs    = "allLogs"
	GroupAudit      = "audit"
	allMetrics      = "AllMetrics"
)

// Category is one diagnostic settings category of a resource type.
type Category struct {
	Name   string
	Type   string
	Groups []string
}

// catalogEntry lists a resource type's log categories (audit ones flagged) and
// metric categories.
type catalogEntry struct {
	logs    []string
	audit   []string
	metrics []string
}

// categoryCatalog maps a lowercased resource type to its categories, as
// Diagnostic Settings Category - List returns them. It carries only types whose
// full list is taken from Microsoft's supported-logs reference
// (https://learn.microsoft.com/azure/azure-monitor/reference/supported-logs/),
// because categories are enforced for every type listed here. Any other type
// accepts any category.
func categoryCatalog() map[string]catalogEntry {
	am := []string{allMetrics}
	storageMetrics := []string{"Transaction", "Capacity"}

	return map[string]catalogEntry{
		"microsoft.operationalinsights/workspaces": {logs: []string{"Jobs", "SummaryLogs"}, audit: []string{"Audit"}, metrics: am},
		"microsoft.keyvault/vaults": {
			logs: []string{"AzurePolicyEvaluationDetails"}, audit: []string{"AuditEvent"}, metrics: am,
		},
		"microsoft.storage/storageaccounts": {metrics: storageMetrics},
		"microsoft.storage/storageaccounts/blobservices": {
			logs: []string{"StorageRead"}, audit: []string{"StorageWrite", "StorageDelete"}, metrics: storageMetrics,
		},
		"microsoft.network/networksecuritygroups": {
			logs: []string{"NetworkSecurityGroupEvent", "NetworkSecurityGroupFlowEvent", "NetworkSecurityGroupRuleCounter"},
		},
	}
}

// resourceTypeOf returns the lowercased provider/type[/childType...] of an ARM
// resource id, or "" when the id names no provider resource.
func resourceTypeOf(uri string) string {
	parts := strings.Split(strings.Trim(uri, "/"), "/")

	idx := -1

	for i, p := range parts {
		if strings.EqualFold(p, "providers") {
			idx = i
		}
	}

	if idx < 0 || idx+2 >= len(parts) {
		return ""
	}

	rest := parts[idx+1:]
	typ := []string{rest[0], rest[1]}

	for i := 3; i < len(rest); i += 2 {
		typ = append(typ, rest[i])
	}

	return strings.ToLower(strings.Join(typ, "/"))
}

// Categories returns the diagnostic settings categories of the resource uri,
// and whether its type is cataloged. An uncataloged type reports AllMetrics.
func Categories(uri string) ([]Category, bool) {
	entry, ok := categoryCatalog()[resourceTypeOf(uri)]
	if !ok {
		return []Category{{Name: allMetrics, Type: CategoryMetrics, Groups: []string{}}}, false
	}

	var out []Category

	for _, name := range entry.audit {
		out = append(out, Category{Name: name, Type: CategoryLogs, Groups: []string{GroupAudit, GroupAllLogs}})
	}

	for _, name := range entry.logs {
		out = append(out, Category{Name: name, Type: CategoryLogs, Groups: []string{GroupAllLogs}})
	}

	for _, name := range entry.metrics {
		out = append(out, Category{Name: name, Type: CategoryMetrics, Groups: []string{}})
	}

	return out, true
}

// findCategory returns the named category of a cataloged type.
func findCategory(cats []Category, name, typ string) bool {
	for _, c := range cats {
		if c.Type == typ && strings.EqualFold(c.Name, name) {
			return true
		}
	}

	return false
}

// expandGroup returns the log category names a category group covers.
func expandGroup(cats []Category, group string) []string {
	var out []string

	for _, c := range cats {
		if c.Type != CategoryLogs {
			continue
		}

		for _, g := range c.Groups {
			if strings.EqualFold(g, group) {
				out = append(out, c.Name)
			}
		}
	}

	return out
}
