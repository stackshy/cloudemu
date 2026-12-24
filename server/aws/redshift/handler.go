// Package redshift implements the AWS Redshift query-protocol as a server.Handler.
// Point the real aws-sdk-go-v2 Redshift client at a Server registered with this
// handler and Cluster/ClusterSnapshot operations work against an in-memory
// relationaldb driver.
//
// Redshift shares the AWS query wire shape with EC2 and RDS (POST + form-encoded
// body, XML response). To keep dispatch unambiguous, this handler's Matches
// predicate parses the form body once and only claims requests whose Action is
// one of the known Redshift operations. Register order matters: RDS first
// (DBInstance/DBCluster verbs), then Redshift (Cluster verbs), then EC2 as the
// catch-all. Verbs shared with other services (tags, DescribeEvents) are
// claimed only when the request is meant for Redshift.
package redshift

import (
	"context"
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	redshiftprovider "github.com/stackshy/cloudemu/v2/providers/aws/redshift"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// Namespace is the XML namespace for AWS Redshift responses.
const Namespace = "http://redshift.amazonaws.com/doc/2012-12-01/"

const actionModifyClusterIamRoles = "ModifyClusterIamRoles"

const (
	formContentType  = "application/x-www-form-urlencoded"
	maxFormBodyBytes = 1 << 20
)

// redshiftActions is the set of Action values this handler recognizes. Matches
// uses it to decide whether to claim a request.
var redshiftActions = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"CreateCluster":                  {},
	"DescribeClusters":               {},
	"ModifyCluster":                  {},
	actionModifyClusterIamRoles:      {},
	"DeleteCluster":                  {},
	"RebootCluster":                  {},
	"CreateClusterSnapshot":          {},
	"ModifyClusterSnapshot":          {},
	"DescribeClusterSnapshots":       {},
	"DeleteClusterSnapshot":          {},
	"RestoreFromClusterSnapshot":     {},
	"GetClusterCredentials":          {},
	"PauseCluster":                   {},
	"ResumeCluster":                  {},
	"CreateClusterParameterGroup":    {},
	"DescribeClusterParameterGroups": {},
	"DeleteClusterParameterGroup":    {},
	"ModifyClusterParameterGroup":    {},
	"DescribeClusterParameters":      {},
	"ResetClusterParameterGroup":     {},
	"CreateClusterSubnetGroup":       {},
	"DescribeClusterSubnetGroups":    {},
	"DeleteClusterSubnetGroup":       {},
	"CreateTags":                     {},
	"DeleteTags":                     {},
	"DescribeTags":                   {},
	actionDescribeEvents:             {},
	"CreateEventSubscription":        {},
	"DescribeEventSubscriptions":     {},
	"ModifyEventSubscription":        {},
	"DeleteEventSubscription":        {},
	"DescribeEventCategories":        {},
}

// clusterGroupManager is the AWS-specific parameter/subnet-group surface, not
// part of the shared relationaldb driver; the handler type-asserts for it.
type clusterGroupManager interface {
	CreateClusterParameterGroup(
		ctx context.Context, name, family, description string, tags map[string]string,
	) (*redshiftprovider.ParameterGroup, error)
	DescribeClusterParameterGroups(ctx context.Context, names []string) ([]redshiftprovider.ParameterGroup, error)
	DeleteClusterParameterGroup(ctx context.Context, name string) error
	ModifyClusterParameterGroup(
		ctx context.Context, name string, params []rdbdriver.Parameter,
	) (*redshiftprovider.ParameterGroup, error)
	DescribeClusterParameters(ctx context.Context, name string) ([]rdbdriver.Parameter, error)
	ResetClusterParameterGroup(
		ctx context.Context, name string, paramNames []string, resetAll bool,
	) (*redshiftprovider.ParameterGroup, error)
	CreateClusterSubnetGroup(
		ctx context.Context, name, description string, subnetIDs []string, tags map[string]string,
	) (*redshiftprovider.SubnetGroup, error)
	DescribeClusterSubnetGroups(ctx context.Context, names []string) ([]redshiftprovider.SubnetGroup, error)
	ModifyClusterSubnetGroup(
		ctx context.Context, name string, description *string, subnetIDs []string,
	) (*redshiftprovider.SubnetGroup, error)
	DeleteClusterSubnetGroup(ctx context.Context, name string) error
}

// clusterPauser is the AWS-only PauseCluster/ResumeCluster surface, kept off
// the shared relationaldb driver; the handler discovers it by type assertion
// and answers InvalidAction when the backing driver does not implement it.
type clusterPauser interface {
	PauseCluster(ctx context.Context, id string) (*rdbdriver.Cluster, error)
	ResumeCluster(ctx context.Context, id string) (*rdbdriver.Cluster, error)
}

// clusterIAMRoleModifier is the AWS-only ModifyClusterIamRoles surface.
type clusterIAMRoleModifier interface {
	ModifyClusterIamRoles(
		ctx context.Context, id string, add, remove []string, defaultRole *string,
	) (*rdbdriver.Cluster, error)
}

// snapshotModifier is the AWS-only ModifyClusterSnapshot surface.
type snapshotModifier interface {
	ModifyClusterSnapshot(ctx context.Context, id string, retention *int, force bool) (*rdbdriver.ClusterSnapshot, error)
}

// resourceTagger is the AWS-specific Redshift tagging surface.
type resourceTagger interface {
	CreateTags(ctx context.Context, resourceName string, tags map[string]string) error
	DeleteTags(ctx context.Context, resourceName string, keys []string) error
	DescribeTags(ctx context.Context, resourceName string) (map[string]string, error)
	DescribeTaggedResources(ctx context.Context, f *redshiftprovider.TagFilter) ([]redshiftprovider.TaggedResource, error)
}

// finalSnapshotDeleter deletes a cluster after taking its final snapshot.
type finalSnapshotDeleter interface {
	DeleteClusterWithFinalSnapshot(ctx context.Context, id, snapshotID string, retention *int) error
}

// Handler serves Redshift query-protocol requests.
type Handler struct {
	db rdbdriver.RelationalDB
}

// New returns a Redshift handler backed by db.
func New(db rdbdriver.RelationalDB) *Handler {
	return &Handler{db: db}
}

// Matches returns true if the request looks like an AWS Redshift query-protocol
// call (POST + form-encoded body whose Action is one of the known Redshift
// operations). Calling ParseForm here caches the parsed form on the request so
// ServeHTTP can use it without re-reading the body.
func (*Handler) Matches(r *http.Request) bool {
	if r.Header.Get("X-Amz-Target") != "" {
		return false
	}

	if r.Method != http.MethodPost {
		return false
	}

	if !strings.HasPrefix(r.Header.Get("Content-Type"), formContentType) {
		return false
	}

	r.Body = http.MaxBytesReader(nil, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		return false
	}

	action := r.Form.Get("Action")
	if !knownAction(action) {
		return false
	}

	// CreateTags/DeleteTags/DescribeTags are generic tag verbs shared with EC2
	// and ELBv2 on the same query protocol. Redshift registers before both, so
	// claim these only when the SigV4 credential scope names "redshift";
	// otherwise let them fall through to the owning handler.
	if _, ambiguous := ambiguousTagActions[action]; ambiguous {
		return awsquery.CredentialScopeService(r.Header.Get("Authorization")) == scopeRedshift
	}

	// The event verbs are also RDS verbs, and DescribeEvents is an ElastiCache
	// verb too. Pass on a request signed for another service, or one naming
	// another API version.
	if _, shared := sharedEventActions[action]; shared {
		return ownsSharedRequest(r)
	}

	return true
}

// sharedEventActions are the event verbs Redshift shares with RDS, and for
// DescribeEvents also with ElastiCache.
var sharedEventActions = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	actionDescribeEvents:         {},
	"CreateEventSubscription":    {},
	"DescribeEventSubscriptions": {},
	"ModifyEventSubscription":    {},
	"DeleteEventSubscription":    {},
	"DescribeEventCategories":    {},
}

// ambiguousTagActions are the tag verbs Redshift shares with other
// query-protocol services (EC2 CreateTags/DeleteTags, ELBv2 DescribeTags).
var ambiguousTagActions = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"CreateTags":   {},
	"DeleteTags":   {},
	"DescribeTags": {},
}

// ServeHTTP dispatches on Action. The form has already been parsed by Matches.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	action := r.Form.Get("Action")

	switch action {
	case "CreateCluster":
		h.createCluster(w, r)
	case "DescribeClusters":
		h.describeClusters(w, r)
	case "ModifyCluster":
		h.modifyCluster(w, r)
	case actionModifyClusterIamRoles:
		h.modifyClusterIamRoles(w, r)
	case "DeleteCluster":
		h.deleteCluster(w, r)
	case "RebootCluster":
		h.rebootCluster(w, r)
	case "CreateClusterSnapshot":
		h.createClusterSnapshot(w, r)
	case "DescribeClusterSnapshots":
		h.describeClusterSnapshots(w, r)
	case "ModifyClusterSnapshot":
		h.modifyClusterSnapshot(w, r)
	case "DeleteClusterSnapshot":
		h.deleteClusterSnapshot(w, r)
	case "RestoreFromClusterSnapshot":
		h.restoreFromClusterSnapshot(w, r)
	case "GetClusterCredentials":
		h.getClusterCredentials(w, r)
	case "PauseCluster":
		h.pauseCluster(w, r)
	case "ResumeCluster":
		h.resumeCluster(w, r)
	case "CreateClusterParameterGroup":
		h.createClusterParameterGroup(w, r)
	case "DescribeClusterParameterGroups":
		h.describeClusterParameterGroups(w, r)
	case "DeleteClusterParameterGroup":
		h.deleteClusterParameterGroup(w, r)
	case "ModifyClusterParameterGroup":
		h.modifyClusterParameterGroup(w, r)
	case "DescribeClusterParameters":
		h.describeClusterParameters(w, r)
	case "ResetClusterParameterGroup":
		h.resetClusterParameterGroup(w, r)
	case "CreateClusterSubnetGroup":
		h.createClusterSubnetGroup(w, r)
	case "DescribeClusterSubnetGroups":
		h.describeClusterSubnetGroups(w, r)
	case "DeleteClusterSubnetGroup":
		h.deleteClusterSubnetGroup(w, r)
	case "CreateTags":
		h.createTags(w, r)
	case "DeleteTags":
		h.deleteTags(w, r)
	case "DescribeTags":
		h.describeTags(w, r)
	case actionDescribeEvents:
		h.describeEvents(w, r)
	case "CreateEventSubscription":
		h.createEventSubscription(w, r)
	case "DescribeEventSubscriptions":
		h.describeEventSubscriptions(w, r)
	case "ModifyEventSubscription":
		h.modifyEventSubscription(w, r)
	case "DeleteEventSubscription":
		h.deleteEventSubscription(w, r)
	case "DescribeEventCategories":
		h.describeEventCategories(w, r)
	default:
		h.serveFeature(w, r, action)
	}
}

// writeErr maps cloudemu errors to Redshift XML error responses.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	var fault *redshiftprovider.FaultError

	switch {
	case errors.As(err, &fault):
		awsquery.WriteXMLError(w, faultStatus(fault.AWSCode), fault.AWSCode, msg)
	case errors.Is(err, rdbdriver.ErrInvalidParameterCombination):
		awsquery.WriteXMLError(w, http.StatusBadRequest, codeInvalidCombination, msg)
	case cerrors.IsNotFound(err):
		awsquery.WriteXMLError(w, http.StatusNotFound, notFoundCode(err), msg)
	case cerrors.IsAlreadyExists(err):
		awsquery.WriteXMLError(w, http.StatusBadRequest, alreadyExistsCode(err), msg)
	case cerrors.IsInvalidArgument(err):
		awsquery.WriteXMLError(w, http.StatusBadRequest, invalidArgumentCode(err), msg)
	case cerrors.IsFailedPrecondition(err):
		awsquery.WriteXMLError(w, http.StatusBadRequest, invalidStateCode(err), msg)
	case cerrors.GetCode(err) == cerrors.ResourceExhausted:
		awsquery.WriteXMLError(w, http.StatusBadRequest, "TagLimitExceededFault", msg)
	default:
		awsquery.WriteXMLError(w, http.StatusInternalServerError, "InternalFailure", msg)
	}
}

// codeInvalidCombination is the error for parameters that do not go together.
const codeInvalidCombination = "InvalidParameterCombination"

// faultStatus is the HTTP status the API reference gives for an error code.
func faultStatus(code string) int {
	switch code {
	case "ClusterSecurityGroupNotFound", "AuthorizationNotFound", "ReservedNodeNotFound", "ReservedNodeOfferingNotFound":
		return http.StatusNotFound
	default:
		return http.StatusBadRequest
	}
}

// codeResourceNotFound is the fault for a missing resource with no more
// specific code, such as an unknown ARN in a tag call.
const codeResourceNotFound = "ResourceNotFoundFault"

// invalidArgumentCode picks the AWS fault code for a bad-input error by its
// message. A bad snapshot retention period or tag has its own fault.
func invalidArgumentCode(err error) string {
	msg := err.Error()

	switch {
	case strings.Contains(msg, "snapshot retention period"):
		return "InvalidRetentionPeriodFault"
	case strings.Contains(msg, "IAM role quota"):
		return "IamRoleQuotaExceededFault"
	case strings.Contains(msg, "invalid tag"):
		return "InvalidTagFault"
	}

	return "InvalidParameterValue"
}

// notFoundCode picks the AWS-shaped error code based on the error message.
func notFoundCode(err error) string {
	msg := err.Error()

	switch {
	case strings.Contains(msg, "taggable resource"):
		return codeResourceNotFound
	case strings.Contains(msg, "cluster snapshot"):
		return "ClusterSnapshotNotFound"
	case strings.Contains(msg, "parameter group"):
		return "ClusterParameterGroupNotFound"
	case strings.Contains(msg, "subnet group"):
		return "ClusterSubnetGroupNotFoundFault"
	case strings.Contains(msg, "cluster"):
		return "ClusterNotFound"
	default:
		return codeResourceNotFound
	}
}

// invalidStateCode picks the AWS-shaped fault code for a failed-precondition
// error by its message: an in-use subnet or parameter group has its own fault
// code, everything else is a generic invalid cluster state (wrong-state reboot,
// pause/resume, start/stop).
func invalidStateCode(err error) string {
	msg := err.Error()

	switch {
	case strings.Contains(msg, "subnet group"):
		return "ClusterSubnetGroupInUseFault"
	case strings.Contains(msg, "parameter group"):
		return "InvalidClusterParameterGroupStateFault"
	default:
		return "InvalidClusterState"
	}
}

func alreadyExistsCode(err error) string {
	msg := err.Error()

	switch {
	case strings.Contains(msg, "cluster snapshot"):
		return "ClusterSnapshotAlreadyExists"
	case strings.Contains(msg, "cluster"):
		return "ClusterAlreadyExists"
	default:
		return "ResourceAlreadyExistsFault"
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return scopeRedshift }

// IAMChecks names the IAM action of a request from the form Action that
// ServeHTTP dispatches on. An Action the handler does not know is authorized
// as such and then answered with InvalidAction, so nothing runs.
func (h *Handler) IAMChecks(r *http.Request, _ awsauthz.Scope) ([]awsauthz.Check, bool) {
	return awsauthz.QueryChecks(r, h.IAMService())
}
