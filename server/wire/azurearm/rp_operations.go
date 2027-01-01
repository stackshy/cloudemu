package azurearm

// OperationDisplay describes the localized metadata of an ARM resource provider operation.
type OperationDisplay struct {
	Provider    string `json:"provider"`
	Resource    string `json:"resource"`
	Operation   string `json:"operation"`
	Description string `json:"description"`
}

// RPOperation describes one operation returned by /providers/{namespace}/operations.
type RPOperation struct {
	Name         string           `json:"name"`
	IsDataAction *bool            `json:"isDataAction,omitempty"`
	Origin       string           `json:"origin,omitempty"`
	Display      OperationDisplay `json:"display"`
}

// RPOperationList is the standard ARM {value:[...]} envelope for provider operations.
type RPOperationList struct {
	Value []RPOperation `json:"value"`
}
