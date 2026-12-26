package deployments

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/azure/deployments/template"
	"github.com/stackshy/cloudemu/v2/server/azure/subscriptions"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
)

const (
	modeIncremental = "Incremental"
	modeComplete    = "Complete"

	// headerAsyncOperation is ARM's poll-URL header.
	headerAsyncOperation = "Azure-AsyncOperation"

	stateSucceeded = "Succeeded"
	stateFailed    = "Failed"

	failedMessage = "At least one resource deployment operation failed. Please list deployment operations for details. " +
		"Please see https://aka.ms/arm-deployment-operations for usage details."
)

// deploymentRequest is the body of PUT, validate and whatIf.
type deploymentRequest struct {
	Location   string             `json:"location"`
	Tags       map[string]string  `json:"tags"`
	Properties *requestProperties `json:"properties"`
}

type requestProperties struct {
	Template       json.RawMessage            `json:"template"`
	TemplateLink   json.RawMessage            `json:"templateLink"`
	Parameters     map[string]json.RawMessage `json:"parameters"`
	ParametersLink json.RawMessage            `json:"parametersLink"`
	Mode           string                     `json:"mode"`
	WhatIfSettings *whatIfSettings            `json:"whatIfSettings"`
}

// whatIfSettings is the optional what-if result shape request.
type whatIfSettings struct {
	ResultFormat string `json:"resultFormat"`
}

func present(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null" && s != "{}"
}

// decode parses a request body and checks it carries properties. It writes the
// error response and returns false on a bad request.
func decode(w http.ResponseWriter, r *http.Request) (*deploymentRequest, bool) {
	var req deploymentRequest
	if !decodeBody(w, r, &req) {
		return nil, false
	}

	if req.Properties == nil {
		azurearm.WriteError(w, http.StatusBadRequest, codeInvalidContent,
			"The request content was invalid and could not be deserialized: 'Required property 'properties' not found in JSON.'.")

		return nil, false
	}

	return &req, true
}

// unquotedTemplateKey matches the bare `template:` key az CLI writes when it
// splices the template into the request body to keep its whitespace. Real ARM
// reads it because its JSON parser accepts unquoted property names.
var unquotedTemplateKey = regexp.MustCompile(`([,{]\s*)template(\s*:)`)

// decodeBody reads a deployment request body, accepting the unquoted
// `template:` key az CLI sends. It writes the error response on failure.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, azurearm.MaxBodyBytes))
	if err != nil {
		azurearm.WriteError(w, http.StatusBadRequest, codeInvalidContent, err.Error())
		return false
	}

	err = json.Unmarshal(raw, v)
	if err != nil {
		fixed := unquotedTemplateKey.ReplaceAll(raw, []byte(`${1}"template"${2}`))
		if json.Unmarshal(fixed, v) == nil {
			return true
		}

		azurearm.WriteError(w, http.StatusBadRequest, codeInvalidContent, err.Error())

		return false
	}

	return true
}

// apiError is a request-level failure, written as an ARM error with optional
// inner details.
type apiError struct {
	status  int
	body    errorBody
	details []driver.ErrorDetail
}

func newAPIError(status int, code, message string) *apiError {
	return &apiError{status: status, body: errorBody{Code: code, Message: message}}
}

func (e *apiError) write(w http.ResponseWriter) {
	body := e.body
	body.Details = renderDetails(e.details)

	azurearm.WriteJSON(w, e.status, struct {
		Error errorBody `json:"error"`
	}{body})
}

// prepared is a validated deployment request: its template bound to the
// resolved parameters and expanded into an ordered resource plan.
type prepared struct {
	req      *deploymentRequest
	template *template.Template
	session  *template.Session
	plan     []*template.Resource
	// location is the canonical region of a subscription-scope deployment.
	location string
}

// checkRequest rejects the request shapes cloudemu does not deploy and the
// ones that are malformed, before the template is looked at.
func checkRequest(props *requestProperties, subscriptionScope bool) *apiError {
	if present(props.TemplateLink) || present(props.ParametersLink) {
		return newAPIError(http.StatusNotImplemented, codeNotImplemented,
			"templateLink and parametersLink are not supported: cloudemu cannot fetch a remote template. Send the template inline.")
	}

	// ARM takes the mode enum in any case (az's network commands send
	// "incremental"); it is stored in the enum's casing.
	switch {
	case strings.EqualFold(props.Mode, modeIncremental):
		props.Mode = modeIncremental
	case strings.EqualFold(props.Mode, modeComplete):
		props.Mode = modeComplete

		if subscriptionScope {
			return newAPIError(http.StatusBadRequest, codeInvalidContent,
				"The deployment mode 'Complete' is not supported for subscription level deployments. "+
					"Only resource group deployments support the 'Complete' mode.")
		}
	case props.Mode == "":
		return newAPIError(http.StatusBadRequest, codeInvalidContent,
			"The request content was invalid and could not be deserialized: 'Required property 'mode' not found in JSON.'.")
	default:
		return newAPIError(http.StatusBadRequest, codeInvalidContent,
			"The deployment mode '"+props.Mode+"' is not valid. The supported modes are 'Incremental' and 'Complete'.")
	}

	if !present(props.Template) {
		return newAPIError(http.StatusBadRequest, codeInvalidContent,
			"The request content was invalid and could not be deserialized: either 'template' or 'templateLink' is required.")
	}

	return nil
}

// prepare validates a request and evaluates everything that does not need the
// resources to exist: parameters, variables, copy loops, conditions and the
// dependency order.
func (h *Handler) prepare(r *http.Request, rt *route, req *deploymentRequest) (*prepared, *apiError) {
	props := req.Properties

	if apiErr := checkRequest(props, rt.subscriptionScope()); apiErr != nil {
		return nil, apiErr
	}

	params, apiErr := decodeParameters(props.Parameters)
	if apiErr != nil {
		return nil, apiErr
	}

	tpl, err := template.Parse(props.Template)
	if err != nil {
		return nil, invalidTemplate(rt, err)
	}

	var group *groupInfo

	location := ""

	if rt.subscriptionScope() {
		var locErr *apiError

		if location, locErr = h.deploymentLocation(rt, req); locErr != nil {
			return nil, locErr
		}

		group = &groupInfo{Location: location}
	} else {
		group = h.resourceGroupInfo(r, rt)
	}

	sess, err := tpl.NewSession(&template.Env{
		Subscription:   rt.sub,
		TenantID:       h.tenant,
		ResourceGroup:  group.name(rt),
		Location:       group.Location,
		DeploymentName: rt.name,
		Mode:           props.Mode,
		Tags:           group.Tags,
		Reader:         h.reader(r),
		Start:          h.now(),
	}, params)
	if err != nil {
		return nil, invalidTemplate(rt, err)
	}

	plan, err := sess.Plan()
	if err != nil {
		return nil, invalidTemplate(rt, err)
	}

	return &prepared{req: req, template: tpl, session: sess, plan: plan, location: location}, nil
}

// invalidTemplate wraps a template failure in the InvalidTemplateDeployment
// error real ARM returns for a template that fails validation.
func invalidTemplate(rt *route, err error) *apiError {
	code, msg := template.CodeInvalidTemplate, err.Error()

	var terr *template.Error
	if errors.As(err, &terr) {
		code, msg = terr.Code, terr.Message
	}

	e := newAPIError(http.StatusBadRequest, "InvalidTemplateDeployment",
		"The template deployment '"+rt.name+"' is not valid according to the validation procedure. "+
			"The tracking id is '"+newGUID()+"'. See inner errors for details.")
	e.details = []driver.ErrorDetail{{Code: code, Message: "Deployment template validation failed: '" + msg + "'."}}

	return e
}

func decodeParameters(raw map[string]json.RawMessage) (map[string]any, *apiError) {
	out := make(map[string]any, len(raw))

	for name, entry := range raw {
		var holder map[string]json.RawMessage
		if err := json.Unmarshal(entry, &holder); err != nil {
			return nil, newAPIError(http.StatusBadRequest, codeInvalidContent,
				"The parameter '"+name+"' must be an object with a 'value' property.")
		}

		if _, isRef := holder["reference"]; isRef {
			return nil, newAPIError(http.StatusNotImplemented, codeNotImplemented,
				"Key Vault parameter references are not supported by cloudemu deployments. Pass the value directly.")
		}

		val, hasValue := holder["value"]
		if !hasValue {
			return nil, newAPIError(http.StatusBadRequest, codeInvalidContent,
				"The parameter '"+name+"' must have a 'value' property.")
		}

		v, err := template.DecodeJSON(val)
		if err != nil {
			return nil, newAPIError(http.StatusBadRequest, codeInvalidContent,
				"The value of parameter '"+name+"' is not valid JSON.")
		}

		out[name] = v
	}

	return out, nil
}

func (h *Handler) put(w http.ResponseWriter, r *http.Request, rt *route) {
	req, ok := decode(w, r)
	if !ok {
		return
	}

	p, apiErr := h.prepare(r, rt, req)
	if apiErr != nil {
		apiErr.write(w)
		return
	}

	// ARM registers the providers a template uses when it is deployed.
	h.registerProviders(h.flatten(r, p, 0))

	d := h.execute(r, rt, p)

	existed, err := h.store.CreateOrUpdateDeployment(r.Context(), d)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	status := http.StatusCreated
	if existed {
		status = http.StatusOK
	}

	body := render(d)

	// A failed deployment is already terminal in this first response, so the
	// SDK pollers do not poll. They read the failure from a top-level error,
	// which is where ARM puts it on the operation-status poll.
	body.Error = body.Properties.Error

	asyncURL := statusURL(r, rt, "op-"+d.CorrelationID)

	// Assigned directly so the header keeps ARM's Azure-AsyncOperation spelling.
	w.Header()[headerAsyncOperation] = []string{asyncURL}
	w.Header().Set("Retry-After", "0")
	azurearm.WriteJSON(w, status, body)
}

// execute deploys the plan in dependency order and returns the deployment
// record. Independent resources keep deploying after a failure; the resources
// that depend on a failed one are skipped, as in ARM.
func (h *Handler) execute(r *http.Request, rt *route, p *prepared) *driver.Deployment {
	start := h.now()

	d := &driver.Deployment{
		Subscription:       rt.sub,
		ResourceGroup:      rt.rg,
		Name:               rt.name,
		Location:           p.location,
		Tags:               p.req.Tags,
		Template:           p.req.Properties.Template,
		ResolvedParameters: storedParameters(p),
		Mode:               p.req.Properties.Mode,
		Timestamp:          start.UTC(),
		CorrelationID:      newGUID(),
		TemplateHash:       p.template.Hash(),
	}

	failed := map[string]bool{}

	for _, res := range p.plan {
		d.Dependencies = append(d.Dependencies, driver.Dependency{
			ID: res.ID, ResourceType: res.Type, ResourceName: res.Name, DependsOn: res.DependsOn,
		})

		if anyFailed(res.DependsOn, failed) {
			failed[res.ID] = true
			continue
		}

		op := h.deployResource(r, rt, p, res)
		d.Operations = append(d.Operations, op)

		if op.State == stateFailed {
			failed[res.ID] = true

			d.ErrorDetails = append(d.ErrorDetails, driver.ErrorDetail{
				Code: op.ErrorCode, Message: op.ErrorMessage, Target: res.ID,
			})

			continue
		}

		d.OutputResources = append(d.OutputResources, res.ID)
	}

	if len(failed) == 0 && d.Mode == modeComplete {
		h.deleteUndeclared(r, rt, p, d)
	}

	if len(failed) == 0 && d.ErrorCode == "" {
		evaluateOutputs(p, d)
	} else if d.ErrorCode == "" {
		d.ErrorCode, d.ErrorMessage = codeDeploymentFailed, failedMessage
	}

	d.ProvisioningState = stateSucceeded
	if d.ErrorCode != "" {
		d.ProvisioningState = stateFailed
	}

	d.DurationMillis = h.now().Sub(start).Milliseconds()

	return d
}

// storedParameters returns the resolved parameters as the record keeps them.
func storedParameters(p *prepared) map[string]driver.Parameter {
	out := map[string]driver.Parameter{}

	for name, prm := range p.session.Parameters() {
		stored := driver.Parameter{Type: prm.Type, Value: prm.Value, Secure: prm.Secure}
		if prm.Secure {
			stored.Value = nil // a secure value is never persisted
		}

		out[name] = stored
	}

	return out
}

func anyFailed(ids []string, failed map[string]bool) bool {
	for _, id := range ids {
		if failed[id] {
			return true
		}
	}

	return false
}

// evaluateOutputs evaluates the template outputs into d, or fails the
// deployment the way ARM does when an output cannot be evaluated.
func evaluateOutputs(p *prepared, d *driver.Deployment) {
	outs, err := p.session.Outputs()
	if err != nil {
		inner, msg := template.CodeInvalidTemplate, err.Error()

		var terr *template.Error
		if errors.As(err, &terr) {
			inner, msg = terr.Code, terr.Message
		}

		d.ErrorCode = "DeploymentOutputEvaluationFailed"
		d.ErrorMessage = "Unable to evaluate template outputs: '" + msg + "'. Please see the details for more information."
		d.ErrorDetails = append(d.ErrorDetails, driver.ErrorDetail{Code: inner, Message: msg})

		return
	}

	d.Outputs = make(map[string]driver.Output, len(outs))
	for name, o := range outs {
		d.Outputs[name] = driver.Output{Type: o.Type, Value: o.Value}
	}
}

// deployResource creates one resource by sending its PUT through the ARM
// router and records the outcome as a deployment operation.
func (h *Handler) deployResource(r *http.Request, rt *route, p *prepared, res *template.Resource) driver.Operation {
	started := h.now()

	op := driver.Operation{
		OperationID:      operationID(rt, res.ID),
		ResourceID:       res.ID,
		ResourceType:     res.Type,
		ResourceName:     res.Name,
		Timestamp:        started.UTC(),
		ServiceRequestID: newGUID(),
	}

	status, code, msg := h.createResource(r, p, res)

	op.DurationMillis = h.now().Sub(started).Milliseconds()
	op.StatusCode = strings.ReplaceAll(http.StatusText(status), " ", "")
	op.State = stateSucceeded

	if code != "" {
		op.State = stateFailed
		op.ErrorCode, op.ErrorMessage = code, msg
	}

	return op
}

// createResource evaluates a planned resource's body and PUTs it. It returns
// the HTTP status and, on failure, the ARM error code and message.
func (h *Handler) createResource(r *http.Request, p *prepared, res *template.Resource) (status int, code, msg string) {
	body, err := p.session.Body(res)
	if err != nil {
		code, msg = template.CodeInvalidTemplate, err.Error()

		var terr *template.Error
		if errors.As(err, &terr) {
			code, msg = terr.Code, terr.Message
		}

		return http.StatusBadRequest, code, msg
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return http.StatusBadRequest, template.CodeInvalidTemplate, "the resource body could not be encoded: " + err.Error()
	}

	rec := h.call(r, http.MethodPut, res.ID, res.APIVersion, payload)

	if rec.Code < http.StatusOK || rec.Code >= http.StatusMultipleChoices {
		code, msg = errorOf(rec.Code, rec.Body.Bytes())
		return rec.Code, code, msg
	}

	code, msg = failedState(rec.Body.Bytes())

	return rec.Code, code, msg
}

// errorOf reads the ARM error code and message from a failed response.
func errorOf(status int, body []byte) (code, msg string) {
	var env struct {
		Error errorBody `json:"error"`
	}

	_ = json.Unmarshal(body, &env)

	code, msg = env.Error.Code, env.Error.Message
	if code == "" {
		code = strings.ReplaceAll(http.StatusText(status), " ", "")
	}

	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}

	return code, msg
}

// failedState detects a 2xx response whose body reports provisioningState
// Failed (a nested deployment that ran and failed) and returns its error.
func failedState(body []byte) (code, msg string) {
	var res struct {
		Properties struct {
			State string    `json:"provisioningState"`
			Error errorBody `json:"error"`
		} `json:"properties"`
	}

	if json.Unmarshal(body, &res) != nil || !strings.EqualFold(res.Properties.State, stateFailed) {
		return "", ""
	}

	code, msg = res.Properties.Error.Code, res.Properties.Error.Message
	if code == "" {
		code = codeDeploymentFailed
	}

	return code, msg
}

// deploymentLocation checks the location a subscription-scope deployment is
// stored in: it is required, must be a region, and cannot change once the
// deployment name has been used.
func (h *Handler) deploymentLocation(rt *route, req *deploymentRequest) (string, *apiError) {
	loc := strings.TrimSpace(req.Location)
	if loc == "" {
		return "", newAPIError(http.StatusBadRequest, codeInvalidContent,
			"The deployment location must be specified for subscription level deployments. "+
				"The request content was invalid: 'Required property 'location' not found in JSON.'.")
	}

	if !subscriptions.IsRegion(loc) {
		return "", newAPIError(http.StatusBadRequest, "LocationNotAvailableForResourceGroup",
			"The provided location '"+loc+"' is not available for resource group. "+
				"List of available regions can be found at the locations API.")
	}

	canonical := subscriptions.CanonicalLocation(loc)

	if prev, ok := h.store.Recorded(rt.sub, rt.rg, rt.name); ok && prev.Location != "" &&
		subscriptions.NormalizeLocation(prev.Location) != subscriptions.NormalizeLocation(canonical) {
		return "", newAPIError(http.StatusBadRequest, "InvalidDeploymentLocation",
			"Invalid deployment location '"+canonical+"'. The deployment '"+rt.name+"' already exists in location '"+
				prev.Location+"'.")
	}

	return canonical, nil
}
