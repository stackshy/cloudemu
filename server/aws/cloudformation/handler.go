// Package cloudformation implements the AWS CloudFormation query protocol as a
// server.Handler. Point the real aws-sdk-go-v2 CloudFormation client (or a SAM /
// CDK / CFN deploy) at a Server registered with this handler and stack
// operations run against the in-memory orchestrator, provisioning each resource
// through the backing AWS service drivers.
//
// CloudFormation shares the AWS query wire shape (POST + form-encoded body, XML
// response) with EC2, RDS, IAM, SNS, and ElastiCache. To keep dispatch
// unambiguous, Matches parses the form once and claims only requests whose
// Action is one of the known CloudFormation operations. The EC2 handler is the
// catch-all for other query-protocol actions, so this handler MUST register
// before EC2.
//
// Coverage (query protocol):
//
//	CreateStack                API.CreateStack
//	UpdateStack                API.UpdateStack
//	ContinueUpdateRollback     API.ContinueUpdateRollback
//	DeleteStack                API.DeleteStack
//	DescribeStacks             API.DescribeStacks
//	DescribeStackEvents        API.DescribeStackEvents
//	ListStacks                 API.ListStacks
//	DescribeStackResources     API.DescribeStackResources
//	ListStackResources         API.ListStackResources
//	GetTemplate                API.GetTemplate
//	ValidateTemplate           API.ValidateTemplate
//	GetTemplateSummary         API.GetTemplateSummary
//	CreateChangeSet            API.CreateChangeSet
//	DescribeChangeSet          API.DescribeChangeSet
//	ListChangeSets             API.ListChangeSets
//	ExecuteChangeSet           API.ExecuteChangeSet
//	DeleteChangeSet            API.DeleteChangeSet
//	ListExports                API.ListExports
//	ListImports                API.ListImports
//	UpdateTerminationProtection API.UpdateTerminationProtection
//	DescribeAccountLimits      API.DescribeAccountLimits
//	EstimateTemplateCost       API.EstimateTemplateCost
//	SetStackPolicy             API.SetStackPolicy
//	GetStackPolicy             API.GetStackPolicy
//	CancelUpdateStack          API.CancelUpdateStack
//	RollbackStack              API.RollbackStack
//
// Templates may be JSON or YAML, given inline (TemplateBody) or as an S3
// object URL (TemplateURL).
package cloudformation

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

// Namespace is the XML namespace for CloudFormation query responses.
const Namespace = "http://cloudformation.amazonaws.com/doc/2010-05-15/"

const (
	maxFormBodyBytes = 8 << 20 // templates can be large
)

// cfnActions is the set of Action values this handler recognizes.
var cfnActions = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"CreateStack":            {},
	"UpdateStack":            {},
	"ContinueUpdateRollback": {},
	"DeleteStack":            {},
	"DescribeStacks":         {},
	"DescribeStackEvents":    {},
	"ListStacks":             {},
	"DescribeStackResources": {},
	"ListStackResources":     {},
	"GetTemplate":            {},
	"ValidateTemplate":       {},
	"GetTemplateSummary":     {},
	actionCreateChangeSet:    {},
	actionDescribeChangeSet:  {},
	actionListChangeSets:     {},
	actionExecuteChangeSet:   {},
	actionDeleteChangeSet:    {},

	actionListExports:                 {},
	actionListImports:                 {},
	actionUpdateTerminationProtection: {},
	actionDescribeAccountLimits:       {},
	actionEstimateTemplateCost:        {},

	actionSetStackPolicy:    {},
	actionGetStackPolicy:    {},
	actionCancelUpdateStack: {},
	actionRollbackStack:     {},
}

// Handler serves CloudFormation query-protocol requests against a stack API.
type Handler struct {
	api cfn.API
}

// New returns a CloudFormation handler backed by api.
func New(api cfn.API) *Handler {
	return &Handler{api: api}
}

// Matches reports whether the request is an AWS CloudFormation query-protocol
// call (POST + form-encoded body whose Action is one of the known operations).
// Parsing the form here caches it on the request for ServeHTTP.
func (*Handler) Matches(r *http.Request) bool {
	if !awsquery.IsFormPost(r) {
		return false
	}

	r.Body = http.MaxBytesReader(nil, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		return false
	}

	return claimsQuery(r)
}

// signingName is the SigV4 signing name of the service.
const signingName = "cloudformation"

// Routes declares CloudFormation's query calls. The action is in the form body,
// which the query normalizer parses before routing, so the route is a
// predicate the router tries in declared order.
func (*Handler) Routes() []server.Route {
	return []server.Route{{Service: signingName, Owns: claimsQuery}}
}

// claimsQuery reports whether r, a request whose form is parsed, is a CloudFormation query call.
func claimsQuery(r *http.Request) bool {
	if !awsquery.IsFormPost(r) {
		return false
	}

	_, ok := cfnActions[r.Form.Get("Action")]

	return ok
}

// ServeHTTP dispatches on Action. The form was parsed by Matches.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Form.Get("Action") {
	case "CreateStack":
		h.createStack(w, r)
	case "UpdateStack":
		h.updateStack(w, r)
	case "ContinueUpdateRollback":
		h.continueUpdateRollback(w, r)
	case "DeleteStack":
		h.deleteStack(w, r)
	case "DescribeStacks":
		h.describeStacks(w, r)
	case "DescribeStackEvents":
		h.describeStackEvents(w, r)
	case "ListStacks":
		h.listStacks(w, r)
	case "DescribeStackResources":
		h.describeStackResources(w, r)
	case "ListStackResources":
		h.listStackResources(w, r)
	case "GetTemplate":
		h.getTemplate(w, r)
	case "ValidateTemplate":
		h.validateTemplate(w, r)
	case "GetTemplateSummary":
		h.getTemplateSummary(w, r)
	case actionCreateChangeSet, actionDescribeChangeSet, actionListChangeSets, actionExecuteChangeSet, actionDeleteChangeSet:
		h.serveChangeSet(w, r)
	case actionListExports, actionListImports, actionUpdateTerminationProtection, actionDescribeAccountLimits,
		actionEstimateTemplateCost:
		h.serveAccount(w, r)
	case actionSetStackPolicy, actionGetStackPolicy, actionCancelUpdateStack, actionRollbackStack:
		h.serveStackControl(w, r)
	default:
		awsquery.WriteXMLError(w, http.StatusBadRequest, "InvalidAction",
			"unknown CloudFormation action: "+r.Form.Get("Action"))
	}
}

// writeErr maps cloudemu errors to CloudFormation XML error responses. An
// error that names its own exception, such as
// InsufficientCapabilitiesException, is reported under that name.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	var named *cfn.ExceptionError

	switch {
	case errors.As(err, &named):
		status := http.StatusBadRequest
		if named.Exception() == cfn.ExceptionChangeSetNotFound {
			status = http.StatusNotFound
		}

		awsquery.WriteXMLError(w, status, named.Exception(), msg)
	case cerrors.IsNotFound(err):
		awsquery.WriteXMLError(w, http.StatusBadRequest, "ValidationError", msg)
	case cerrors.IsAlreadyExists(err):
		awsquery.WriteXMLError(w, http.StatusBadRequest, "AlreadyExistsException", msg)
	case cerrors.IsInvalidArgument(err):
		awsquery.WriteXMLError(w, http.StatusBadRequest, "ValidationError", msg)
	default:
		awsquery.WriteXMLError(w, http.StatusInternalServerError, "InternalFailure", msg)
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }

// IAMChecks names the IAM action of a request from the form Action that
// ServeHTTP dispatches on. An Action the handler does not know is authorized
// as such and then answered with InvalidAction, so nothing runs.
func (h *Handler) IAMChecks(r *http.Request, _ awsauthz.Scope) ([]awsauthz.Check, bool) {
	return awsauthz.QueryChecks(r, h.IAMService())
}
