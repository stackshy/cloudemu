// Package elbv2 implements the AWS Elastic Load Balancing v2 (ALB/NLB)
// query-protocol as a server.Handler. Point the real aws-sdk-go-v2
// elasticloadbalancingv2 client at a Server registered with this handler and
// LoadBalancer / TargetGroup / Listener / Rule / target-health operations work
// against an in-memory loadbalancer driver.
//
// ELBv2 shares the AWS query wire shape with EC2 and RDS (POST + form-encoded
// body, XML response). To keep dispatch unambiguous, this handler's Matches
// predicate parses the form body once and only claims requests whose Action is
// one of the known ELBv2 operations. The EC2 handler is the catch-all for all
// other query-protocol actions, so this handler MUST register before EC2. Its
// action set is disjoint from RDS/IAM/Redshift, so ordering relative to those
// is unconstrained.
package elbv2

import (
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// Namespace is the XML namespace for AWS ELBv2 responses.
const Namespace = "http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"

const (
	maxFormBodyBytes = 1 << 20
)

// elbActions is the set of Action values this handler recognizes. Matches uses
// it to decide whether to claim a request.
var elbActions = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"CreateLoadBalancer":             {},
	"ModifyLoadBalancerAttributes":   {},
	"DescribeLoadBalancerAttributes": {},
	"DescribeTags":                   {},
	"AddTags":                        {},
	"RemoveTags":                     {},
	"DescribeLoadBalancers":          {},
	"DeleteLoadBalancer":             {},
	"CreateTargetGroup":              {},
	"DescribeTargetGroups":           {},
	"DeleteTargetGroup":              {},
	"ModifyTargetGroup":              {},
	"DescribeTargetGroupAttributes":  {},
	"ModifyTargetGroupAttributes":    {},
	"CreateListener":                 {},
	"DescribeListeners":              {},
	"DeleteListener":                 {},
	"ModifyListener":                 {},
	"DescribeListenerAttributes":     {},
	"ModifyListenerAttributes":       {},
	opAddListenerCerts:               {},
	opRemoveListenerCerts:            {},
	opDescribeListenerCerts:          {},
	"CreateRule":                     {},
	"DescribeRules":                  {},
	"DeleteRule":                     {},
	"ModifyRule":                     {},
	"SetRulePriorities":              {},
	"SetSecurityGroups":              {},
	"SetSubnets":                     {},
	opSetIPAddressType:               {},
	opDescribeSSLPolicies:            {},
	opDescribeAccountLimits:          {},
	"RegisterTargets":                {},
	"DeregisterTargets":              {},
	"DescribeTargetHealth":           {},

	opDescribeCapacityReservation:  {},
	opModifyCapacityReservation:    {},
	opCreateTrustStore:             {},
	opDescribeTrustStores:          {},
	opModifyTrustStore:             {},
	opDeleteTrustStore:             {},
	opGetTrustStoreBundle:          {},
	opAddTrustStoreRevocations:     {},
	opRemoveTrustStoreRevocations:  {},
	opDescribeTrustStoreRevocation: {},
	opGetTrustStoreRevocation:      {},
	opDescribeTrustStoreAssoc:      {},
	opDeleteSharedTrustStoreAssoc:  {},
	opGetResourcePolicy:            {},
}

// Handler serves ELBv2 query-protocol requests.
type Handler struct {
	lb lbdriver.LoadBalancer
}

// New returns an ELBv2 handler backed by lb.
func New(lb lbdriver.LoadBalancer) *Handler {
	return &Handler{lb: lb}
}

// sharedQueryActions are ELBv2 query actions whose names other query-protocol
// services also use.
//
//nolint:gochecknoglobals // read-only lookup table
var sharedQueryActions = map[string]struct{}{
	"DescribeTags":                {},
	opDescribeAccountLimits:       {},
	opModifyCapacityReservation:   {},
	opDescribeCapacityReservation: {},
	opGetResourcePolicy:           {},
}

// Matches returns true if the request looks like an AWS ELBv2 query-protocol
// call (POST + form-encoded body whose Action is one of the known ELBv2
// operations). Calling ParseForm here caches the parsed form on the request so
// ServeHTTP can use it without re-reading the body.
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
const signingName = "elasticloadbalancing"

// Routes declares ELBv2's query calls. The action is in the form body,
// which the query normalizer parses before routing, so the route is a
// predicate the router tries in declared order.
func (*Handler) Routes() []server.Route {
	return []server.Route{{Service: signingName, Owns: claimsQuery}}
}

// claimsQuery reports whether r, a request whose form is parsed, is an Elastic Load Balancing v2 query call.
func claimsQuery(r *http.Request) bool {
	if !awsquery.IsFormPost(r) {
		return false
	}

	action := r.Form.Get("Action")

	_, ok := elbActions[action]
	if !ok {
		return false
	}

	// DescribeTags and the capacity reservation verbs (shared with EC2),
	// DescribeAccountLimits (CloudFormation) and GetResourcePolicy (Redshift) are
	// query verbs other services use too. Claim them only when the SigV4 credential
	// scope names elbv2, so the other service's handler gets its own calls. An
	// unsigned call has no scope and falls through to the other service: real AWS
	// tells the services apart by endpoint host and rejects unsigned ELBv2 calls
	// anyway, so on the shared port only the scope can decide.
	if _, shared := sharedQueryActions[action]; shared {
		return awsquery.CredentialScopeService(r.Header.Get("Authorization")) == "elasticloadbalancing"
	}

	return true
}

// ServeHTTP dispatches on Action. The form has already been parsed by Matches.
//
//nolint:gocyclo // one case per action; the switch grows with the surface for one-shot dispatch; splitting into sub-routers would be more complex than the switch.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	action := r.Form.Get("Action")

	switch action {
	case "CreateLoadBalancer":
		h.createLoadBalancer(w, r)
	case "DescribeLoadBalancers":
		h.describeLoadBalancers(w, r)
	case "ModifyLoadBalancerAttributes":
		h.modifyLoadBalancerAttributes(w, r)
	case "DescribeLoadBalancerAttributes":
		h.describeLoadBalancerAttributes(w, r)
	case "DescribeTags":
		h.describeTags(w, r)
	case "AddTags":
		h.addTags(w, r)
	case "RemoveTags":
		h.removeTags(w, r)
	case "DeleteLoadBalancer":
		h.deleteLoadBalancer(w, r)
	case "CreateTargetGroup":
		h.createTargetGroup(w, r)
	case "DescribeTargetGroups":
		h.describeTargetGroups(w, r)
	case "DeleteTargetGroup":
		h.deleteTargetGroup(w, r)
	case "ModifyTargetGroup":
		h.modifyTargetGroup(w, r)
	case "DescribeTargetGroupAttributes":
		h.describeTargetGroupAttributes(w, r)
	case "ModifyTargetGroupAttributes":
		h.modifyTargetGroupAttributes(w, r)
	case "CreateListener":
		h.createListener(w, r)
	case "DescribeListeners":
		h.describeListeners(w, r)
	case "DeleteListener":
		h.deleteListener(w, r)
	case "ModifyListener":
		h.modifyListener(w, r)
	case "DescribeListenerAttributes":
		h.describeListenerAttributes(w, r)
	case "ModifyListenerAttributes":
		h.modifyListenerAttributes(w, r)
	case opAddListenerCerts:
		h.addListenerCertificates(w, r)
	case opRemoveListenerCerts:
		h.removeListenerCertificates(w, r)
	case opDescribeListenerCerts:
		h.describeListenerCertificates(w, r)
	case "CreateRule":
		h.createRule(w, r)
	case "DescribeRules":
		h.describeRules(w, r)
	case "DeleteRule":
		h.deleteRule(w, r)
	case "ModifyRule":
		h.modifyRule(w, r)
	case "SetRulePriorities":
		h.setRulePriorities(w, r)
	case "SetSecurityGroups":
		h.setSecurityGroups(w, r)
	case "SetSubnets":
		h.setSubnets(w, r)
	case opSetIPAddressType:
		h.setIPAddressType(w, r)
	case opDescribeSSLPolicies:
		h.describeSSLPolicies(w, r)
	case opDescribeAccountLimits:
		h.describeAccountLimits(w, r)
	case opCreateTrustStore:
		h.createTrustStore(w, r)
	case opDescribeTrustStores:
		h.describeTrustStores(w, r)
	case opModifyTrustStore:
		h.modifyTrustStore(w, r)
	case opDeleteTrustStore:
		h.deleteTrustStore(w, r)
	case opGetTrustStoreBundle:
		h.getTrustStoreBundle(w, r)
	case opAddTrustStoreRevocations:
		h.addTrustStoreRevocations(w, r)
	case opRemoveTrustStoreRevocations:
		h.removeTrustStoreRevocations(w, r)
	case opDescribeTrustStoreRevocation:
		h.describeTrustStoreRevocations(w, r)
	case opGetTrustStoreRevocation:
		h.getTrustStoreRevocationContent(w, r)
	case opDescribeTrustStoreAssoc:
		h.describeTrustStoreAssociations(w, r)
	case opDeleteSharedTrustStoreAssoc:
		h.deleteSharedTrustStoreAssociation(w, r)
	case opGetResourcePolicy:
		h.getResourcePolicy(w, r)
	case opDescribeCapacityReservation:
		h.describeCapacityReservation(w, r)
	case opModifyCapacityReservation:
		h.modifyCapacityReservation(w, r)
	case "RegisterTargets":
		h.registerTargets(w, r)
	case "DeregisterTargets":
		h.deregisterTargets(w, r)
	case "DescribeTargetHealth":
		h.describeTargetHealth(w, r)
	default:
		awsquery.WriteXMLError(w, http.StatusBadRequest,
			"InvalidAction", "unknown ELBv2 action: "+action)
	}
}

// writeErr maps cloudemu errors to ELBv2 XML error responses. The <Message> is
// the human-readable text only: real AWS never leaks an internal error-taxonomy
// name into it, so cerrors.Message strips the canonical code prefix that
// err.Error() would otherwise prepend (e.g. "NotFound: load balancer ...").
func writeErr(w http.ResponseWriter, err error) {
	var coded *lbdriver.CodedError
	if errors.As(err, &coded) {
		awsquery.WriteXMLError(w, http.StatusBadRequest, coded.Code, coded.Message)
		return
	}

	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		awsquery.WriteXMLError(w, http.StatusBadRequest, notFoundCode(err), msg)
	case cerrors.IsAlreadyExists(err):
		awsquery.WriteXMLError(w, http.StatusBadRequest, duplicateNameCode(err), msg)
	case cerrors.IsInvalidArgument(err):
		awsquery.WriteXMLError(w, http.StatusBadRequest, "ValidationError", msg)
	case cerrors.IsFailedPrecondition(err):
		awsquery.WriteXMLError(w, http.StatusBadRequest, failedPreconditionCode(err), msg)
	case cerrors.GetCode(err) == cerrors.ResourceExhausted:
		awsquery.WriteXMLError(w, http.StatusBadRequest, "TooManyCertificates", msg)
	default:
		awsquery.WriteXMLError(w, http.StatusInternalServerError, "InternalFailure", msg)
	}
}

// failedPreconditionCode picks the AWS error code for a FailedPrecondition.
// Deleting a deletion-protected load balancer is OperationNotPermitted; a
// listener rule reusing a priority is PriorityInUse; everything else (a target
// group still referenced by an action) is ResourceInUse.
func failedPreconditionCode(err error) string {
	msg := err.Error()

	switch {
	case strings.Contains(msg, "IpAddressType"):
		return "InvalidConfigurationRequest"
	case strings.Contains(msg, "deletion protection"), strings.Contains(msg, "default certificate"):
		return "OperationNotPermitted"
	case strings.Contains(msg, "priority"):
		return "PriorityInUse"
	default:
		return "ResourceInUse"
	}
}

// duplicateNameCode distinguishes a duplicate target-group name from a
// duplicate load-balancer name so each maps to its own AWS error code.
func duplicateNameCode(err error) string {
	if strings.Contains(err.Error(), "target group") {
		return "DuplicateTargetGroupName"
	}

	return "DuplicateLoadBalancerName"
}

// notFoundCode picks the AWS-shaped error code from the error message. The
// message always carries the resource keyword.
func notFoundCode(err error) string {
	// Order matters: a rule's not-found message embeds the parent listener ARN
	// (which contains "listener"), so "rule" must be checked before "listener"
	// or a RuleNotFound would be misclassified as ListenerNotFound. Likewise
	// "target group" before "target".
	msg := err.Error()

	switch {
	case strings.Contains(msg, "load balancer"):
		return "LoadBalancerNotFound"
	case strings.Contains(msg, "target group"):
		return "TargetGroupNotFound"
	case strings.Contains(msg, "rule"):
		return "RuleNotFound"
	case strings.Contains(msg, "listener"):
		return "ListenerNotFound"
	case strings.Contains(msg, "target"):
		return "TargetGroupNotFound"
	default:
		return "ResourceNotFound"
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
