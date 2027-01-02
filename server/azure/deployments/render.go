package deployments

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const timeLayout = "2006-01-02T15:04:05.0000000Z"

// resourceBody is the Microsoft.Resources/deployments resource.
type resourceBody struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	// Location is where a subscription-scope deployment's data is stored.
	Location   string            `json:"location,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties propertiesBody    `json:"properties"`
	// Error is set only on the response to the PUT of a failed deployment, where
	// SDK pollers read the failure from it; reads carry it in Properties.
	Error *errorBody `json:"error,omitempty"`
}

type propertiesBody struct {
	TemplateHash       string                `json:"templateHash"`
	Parameters         map[string]paramBody  `json:"parameters"`
	Mode               string                `json:"mode"`
	ProvisioningState  string                `json:"provisioningState"`
	Timestamp          string                `json:"timestamp,omitempty"`
	Duration           string                `json:"duration,omitempty"`
	CorrelationID      string                `json:"correlationId"`
	Providers          []providerBody        `json:"providers,omitempty"`
	Dependencies       []dependencyBody      `json:"dependencies,omitempty"`
	Outputs            map[string]outputBody `json:"outputs,omitempty"`
	OutputResources    []idBody              `json:"outputResources,omitempty"`
	ValidatedResources []idBody              `json:"validatedResources,omitempty"`
	Error              *errorBody            `json:"error,omitempty"`
}

// paramBody is one resolved parameter. A secure parameter has no value.
type paramBody struct {
	Type  string `json:"type"`
	Value *any   `json:"value,omitempty"`
}

// outputBody is one template output. A secure output has no value.
type outputBody struct {
	Type  string `json:"type"`
	Value *any   `json:"value,omitempty"`
}

type idBody struct {
	ID string `json:"id"`
}

type providerBody struct {
	Namespace     string             `json:"namespace"`
	ResourceTypes []resourceTypeBody `json:"resourceTypes"`
}

type resourceTypeBody struct {
	ResourceType string   `json:"resourceType"`
	Locations    []string `json:"locations"`
}

type refBody struct {
	ID           string `json:"id"`
	ResourceType string `json:"resourceType"`
	ResourceName string `json:"resourceName"`
}

type dependencyBody struct {
	DependsOn    []refBody `json:"dependsOn"`
	ID           string    `json:"id"`
	ResourceType string    `json:"resourceType"`
	ResourceName string    `json:"resourceName"`
}

type errorBody struct {
	Code    string       `json:"code"`
	Message string       `json:"message"`
	Details []detailBody `json:"details,omitempty"`
}

type detailBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Target  string `json:"target,omitempty"`
}

// operationBody is one DeploymentOperation.
type operationBody struct {
	ID          string             `json:"id"`
	OperationID string             `json:"operationId"`
	Properties  operationPropsBody `json:"properties"`
}

type operationPropsBody struct {
	ProvisioningOperation string         `json:"provisioningOperation"`
	ProvisioningState     string         `json:"provisioningState"`
	Timestamp             string         `json:"timestamp"`
	Duration              string         `json:"duration"`
	ServiceRequestID      string         `json:"serviceRequestId"`
	StatusCode            string         `json:"statusCode"`
	StatusMessage         *statusMessage `json:"statusMessage,omitempty"`
	TargetResource        refBody        `json:"targetResource"`
}

type statusMessage struct {
	Error errorBody `json:"error"`
}

// page is a list response.
type page[T any] struct {
	Value    []T    `json:"value"`
	NextLink string `json:"nextLink,omitempty"`
}

func deploymentID(d *driver.Deployment) string {
	return scopePath(d.Subscription, d.ResourceGroup, "resourceGroups") + "/providers/" + deploymentType + "/" + d.Name
}

// duration formats milliseconds as the ISO 8601 duration ARM reports.
func duration(ms int64) string {
	return "PT" + strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64) + "S"
}

// render builds the ARM deployment resource for a stored record.
func render(d *driver.Deployment) resourceBody {
	props := propertiesBody{
		TemplateHash:      d.TemplateHash,
		Parameters:        renderParameters(d.ResolvedParameters),
		Mode:              d.Mode,
		ProvisioningState: d.ProvisioningState,
		Timestamp:         d.Timestamp.UTC().Format(timeLayout),
		Duration:          duration(d.DurationMillis),
		CorrelationID:     d.CorrelationID,
		Providers:         renderProviders(d.Operations),
		Dependencies:      renderDependencies(d.Dependencies),
		Outputs:           renderOutputs(d.Outputs),
		OutputResources:   renderIDs(d.OutputResources),
	}

	if d.ErrorCode != "" {
		props.Error = &errorBody{Code: d.ErrorCode, Message: d.ErrorMessage, Details: renderDetails(d.ErrorDetails)}
	}

	return resourceBody{
		ID:         deploymentID(d),
		Name:       d.Name,
		Type:       deploymentType,
		Location:   d.Location,
		Tags:       d.Tags,
		Properties: props,
	}
}

func renderDetails(details []driver.ErrorDetail) []detailBody {
	out := make([]detailBody, 0, len(details))
	for _, d := range details {
		out = append(out, detailBody{Code: d.Code, Message: d.Message, Target: d.Target})
	}

	return out
}

// renderParameters reports each resolved parameter. A secure parameter's value
// is never echoed, as in ARM.
func renderParameters(params map[string]driver.Parameter) map[string]paramBody {
	out := make(map[string]paramBody, len(params))

	for name, p := range params {
		b := paramBody{Type: p.Type}

		if !p.Secure {
			v := p.Value
			b.Value = &v
		}

		out[name] = b
	}

	return out
}

// renderOutputs reports each template output. As for a parameter, a secure
// value is never echoed.
func renderOutputs(outputs map[string]driver.Output) map[string]outputBody {
	out := make(map[string]outputBody, len(outputs))

	for name, o := range outputs {
		b := outputBody{Type: o.Type}

		if !o.Secure() {
			v := o.Value
			b.Value = &v
		}

		out[name] = b
	}

	return out
}

func renderIDs(ids []string) []idBody {
	out := make([]idBody, 0, len(ids))
	for _, id := range ids {
		out = append(out, idBody{ID: id})
	}

	return out
}

// renderProviders groups the deployed resource types by resource provider
// namespace, as the deployment's providers list does.
func renderProviders(ops []driver.Operation) []providerBody {
	byNS := map[string][]string{}

	for i := range ops {
		if ops[i].State != stateSucceeded {
			continue
		}

		ns, typ, ok := strings.Cut(ops[i].ResourceType, "/")
		if ok && !contains(byNS[ns], typ) {
			byNS[ns] = append(byNS[ns], typ)
		}
	}

	namespaces := make([]string, 0, len(byNS))
	for ns := range byNS {
		namespaces = append(namespaces, ns)
	}

	sort.Strings(namespaces)

	out := make([]providerBody, 0, len(namespaces))

	for _, ns := range namespaces {
		types := make([]resourceTypeBody, 0, len(byNS[ns]))
		for _, t := range byNS[ns] {
			types = append(types, resourceTypeBody{ResourceType: t, Locations: []string{}})
		}

		out = append(out, providerBody{Namespace: ns, ResourceTypes: types})
	}

	return out
}

func contains(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}

	return false
}

// renderDependencies lists each template resource with the resources it
// depended on.
func renderDependencies(deps []driver.Dependency) []dependencyBody {
	byID := map[string]driver.Dependency{}
	for _, d := range deps {
		byID[d.ID] = d
	}

	out := make([]dependencyBody, 0, len(deps))

	for _, d := range deps {
		if len(d.DependsOn) == 0 {
			continue
		}

		on := make([]refBody, 0, len(d.DependsOn))

		for _, id := range d.DependsOn {
			t := byID[id]
			on = append(on, refBody{ID: id, ResourceType: t.ResourceType, ResourceName: t.ResourceName})
		}

		out = append(out, dependencyBody{DependsOn: on, ID: d.ID, ResourceType: d.ResourceType, ResourceName: d.ResourceName})
	}

	return out
}

// renderOperation builds one DeploymentOperation.
func renderOperation(d *driver.Deployment, op *driver.Operation) operationBody {
	props := operationPropsBody{
		ProvisioningOperation: op.ProvisioningOperation,
		ProvisioningState:     op.State,
		Timestamp:             op.Timestamp.UTC().Format(timeLayout),
		Duration:              duration(op.DurationMillis),
		ServiceRequestID:      op.ServiceRequestID,
		StatusCode:            op.StatusCode,
		TargetResource:        refBody{ID: op.ResourceID, ResourceType: op.ResourceType, ResourceName: op.ResourceName},
	}

	if op.ErrorCode != "" {
		props.StatusMessage = &statusMessage{Error: errorBody{Code: op.ErrorCode, Message: op.ErrorMessage}}
	}

	return operationBody{ID: deploymentID(d) + "/operations/" + op.OperationID, OperationID: op.OperationID, Properties: props}
}

// OperationResults renders the outcome of Microsoft.Resources operations.
type OperationResults struct{}

// RenderOperationResult returns a what-if result, the only one with a body.
func (OperationResults) RenderOperationResult(op *opdriver.Operation) (json.RawMessage, error) {
	if op.Result == nil {
		return nil, nil
	}

	var res driver.WhatIfResult
	if err := json.Unmarshal(op.Result, &res); err != nil {
		return nil, err
	}

	return json.Marshal(res)
}

// RenderErrorDetails returns the errors of the resources a deployment failed
// on.
func (OperationResults) RenderErrorDetails(op *opdriver.Operation) (json.RawMessage, error) {
	if op.Detail == nil {
		return nil, nil
	}

	var details []driver.ErrorDetail
	if err := json.Unmarshal(op.Detail, &details); err != nil {
		return nil, err
	}

	return json.Marshal(renderDetails(details))
}
