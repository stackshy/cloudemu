package driver

import "strings"

// FieldEventHubRule is the diagnostic setting property that names the event hub
// authorization rule to send to.
const FieldEventHubRule = "eventHubAuthorizationRuleId"

// NormalizeURI returns uri with exactly one leading slash and no trailing one.
func NormalizeURI(uri string) string {
	return "/" + strings.Trim(uri, "/")
}

// DestinationIDs returns the ids of the ARM resources a diagnostic setting
// sends to: workspace, storage account and event hub rule.
func DestinationIDs(properties map[string]any) []string {
	var out []string

	for _, f := range []string{"workspaceId", "storageAccountId", FieldEventHubRule} {
		if v, _ := properties[f].(string); v != "" {
			out = append(out, v)
		}
	}

	return out
}
