package armdeployments

// WhatIfResult is the outcome of a what-if preview, see
// https://learn.microsoft.com/en-us/rest/api/resources/deployments/what-if.
type WhatIfResult struct {
	Status     string `json:"status"`
	Properties struct {
		Changes []WhatIfChange `json:"changes"`
	} `json:"properties"`
}

// WhatIfChange is the predicted change to one resource.
type WhatIfChange struct {
	ResourceID string           `json:"resourceId"`
	ChangeType string           `json:"changeType"`
	Before     map[string]any   `json:"before,omitempty"`
	After      map[string]any   `json:"after,omitempty"`
	Delta      []PropertyChange `json:"delta,omitempty"`
}

// PropertyChange is the predicted change to one property. Children holds the
// changes per index of an array.
type PropertyChange struct {
	Path               string           `json:"path"`
	PropertyChangeType string           `json:"propertyChangeType"`
	Before             any              `json:"before,omitempty"`
	After              any              `json:"after,omitempty"`
	Children           []PropertyChange `json:"children,omitempty"`
}
