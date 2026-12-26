package driver

// WhatIfInput is what a preview compares: the resources the evaluated template
// plans, each with its state as it is now, and the resources of the group that
// the template does not declare.
type WhatIfInput struct {
	// Scope is the ARM path of the previewed deployment.
	Scope string
	// Mode is Incremental (also when empty) or Complete.
	Mode string
	// ResultFormat is FullResourcePayloads (also when empty) or ResourceIdOnly.
	ResultFormat string
	Planned      []PlannedResource
	Undeclared   []ExistingResource
}

// PlannedResource is one resource of the evaluated template.
type PlannedResource struct {
	ID         string
	Type       string
	Name       string
	APIVersion string
	// Desired is the body the deployment would send. DesiredErr is set instead
	// when the body reads a resource the deployment has not created yet.
	Desired    map[string]any
	DesiredErr error
	// Before is the resource as it is now and ReadErr the error of its read.
	// Only NotFound means that the resource does not exist.
	Before  map[string]any
	ReadErr error
	// Expanded is set on a nested deployment whose own resources are in the plan.
	Expanded bool
}

// ExistingResource is one resource of the group that the template does not
// declare. Before and ReadErr are those of PlannedResource.
type ExistingResource struct {
	ID      string
	Type    string
	Before  map[string]any
	ReadErr error
	// Locked is set when a management lock forbids deleting the resource.
	Locked bool
}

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
	// UnsupportedReason says why the change could not be predicted.
	UnsupportedReason string `json:"unsupportedReason,omitempty"`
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
