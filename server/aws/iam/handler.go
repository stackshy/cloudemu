// Package iam implements the AWS IAM query-protocol as a server.Handler.
// Point the real aws-sdk-go-v2 IAM client at a Server registered with this
// handler and User/Role/Policy/Group/AccessKey/InstanceProfile operations
// work against an in-memory iam driver.
//
// IAM shares the AWS query wire shape with EC2, RDS, and Redshift (POST +
// form-encoded body, XML response). To keep dispatch unambiguous, this
// handler's Matches predicate parses the form body once and only claims
// requests whose Action is one of the known IAM operations. It MUST register
// before the EC2 catch-all so iam-specific actions aren't swallowed first.
package iam

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// Namespace is the XML namespace for AWS IAM responses. Matches the real
// aws-sdk-go-v2 IAM client expectations (the SDK is namespace-agnostic on
// parse but copies this value back on round-trips).
const Namespace = "https://iam.amazonaws.com/doc/2010-05-08/"

const (
	maxFormBodyBytes = 1 << 20
)

// iamActions maps every Action this handler serves to the IAM resource type
// it is authorized on, as listed under "Actions defined by AWS Identity and
// Access Management (IAM)". Matches uses it to decide whether to claim a
// request.
//
//nolint:gochecknoglobals,goconst // static lookup table of the operation names the dispatch switch lists
var iamActions = map[string]entityKind{
	"CreateUser":                     kindUser,
	"DeleteUser":                     kindUser,
	"GetUser":                        kindUser,
	"ListUsers":                      kindAccount,
	"CreateRole":                     kindRole,
	"DeleteRole":                     kindRole,
	"GetRole":                        kindRole,
	"ListRoles":                      kindAccount,
	"UpdateRole":                     kindRole,
	"UpdateRoleDescription":          kindRole,
	"UpdateAssumeRolePolicy":         kindRole,
	"CreatePolicy":                   kindPolicyName,
	"DeletePolicy":                   kindPolicyARN,
	"GetPolicy":                      kindPolicyARN,
	"ListPolicies":                   kindAccount,
	"CreatePolicyVersion":            kindPolicyARN,
	"GetPolicyVersion":               kindPolicyARN,
	"ListPolicyVersions":             kindPolicyARN,
	"DeletePolicyVersion":            kindPolicyARN,
	"SetDefaultPolicyVersion":        kindPolicyARN,
	"AttachUserPolicy":               kindUser,
	"DetachUserPolicy":               kindUser,
	"AttachRolePolicy":               kindRole,
	"DetachRolePolicy":               kindRole,
	"ListAttachedUserPolicies":       kindUser,
	"ListAttachedRolePolicies":       kindRole,
	"ListEntitiesForPolicy":          kindPolicyARN,
	"CreateGroup":                    kindGroup,
	"DeleteGroup":                    kindGroup,
	"GetGroup":                       kindGroup,
	"ListGroups":                     kindAccount,
	"AddUserToGroup":                 kindGroup,
	"RemoveUserFromGroup":            kindGroup,
	"ListGroupsForUser":              kindUser,
	"CreateAccessKey":                kindUser,
	"DeleteAccessKey":                kindUser,
	"ListAccessKeys":                 kindUser,
	"UpdateAccessKey":                kindUser,
	"CreateInstanceProfile":          kindInstanceProfile,
	"DeleteInstanceProfile":          kindInstanceProfile,
	"GetInstanceProfile":             kindInstanceProfile,
	"ListInstanceProfiles":           kindAccount,
	"ListInstanceProfilesForRole":    kindRole,
	"AddRoleToInstanceProfile":       kindInstanceProfile,
	"RemoveRoleFromInstanceProfile":  kindInstanceProfile,
	"PutRolePolicy":                  kindRole,
	"GetRolePolicy":                  kindRole,
	"DeleteRolePolicy":               kindRole,
	"ListRolePolicies":               kindRole,
	"AttachGroupPolicy":              kindGroup,
	"DetachGroupPolicy":              kindGroup,
	"ListAttachedGroupPolicies":      kindGroup,
	"PutGroupPolicy":                 kindGroup,
	"GetGroupPolicy":                 kindGroup,
	"DeleteGroupPolicy":              kindGroup,
	"ListGroupPolicies":              kindGroup,
	"PutUserPolicy":                  kindUser,
	"GetUserPolicy":                  kindUser,
	"DeleteUserPolicy":               kindUser,
	"ListUserPolicies":               kindUser,
	"TagRole":                        kindRole,
	"UntagRole":                      kindRole,
	"ListRoleTags":                   kindRole,
	"TagUser":                        kindUser,
	"UntagUser":                      kindUser,
	"ListUserTags":                   kindUser,
	"GetAccountAuthorizationDetails": kindAccount,
	"CreateServiceLinkedRole":        kindUnnamed,
	"PutRolePermissionsBoundary":     kindRole,
	"DeleteRolePermissionsBoundary":  kindRole,
	"PutUserPermissionsBoundary":     kindUser,
	"DeleteUserPermissionsBoundary":  kindUser,
	"SimulatePrincipalPolicy":        kindPolicySource,
	"SimulateCustomPolicy":           kindAccount,
	"GetAccountSummary":              kindAccount,
	"GetAccountPasswordPolicy":       kindAccount,
	"UpdateAccountPasswordPolicy":    kindAccount,
	"DeleteAccountPasswordPolicy":    kindAccount,
	"CreateVirtualMFADevice":         kindMFAName,
	"ListMFADevices":                 kindUser,
	"EnableMFADevice":                kindUser,
	"DeactivateMFADevice":            kindUser,
	"DeleteVirtualMFADevice":         kindMFASerial,
	"ListVirtualMFADevices":          kindAccount,
}

// roleTagManager is the AWS-specific role-tagging surface, asserted against the
// provider (not part of the portable IAM driver).
type roleTagManager interface {
	TagRole(ctx context.Context, roleName string, tags map[string]string) error
	UntagRole(ctx context.Context, roleName string, keys []string) error
	ListRoleTags(ctx context.Context, roleName string) (map[string]string, error)
}

// rolePolicyManager is the AWS-specific inline-role-policy surface. It's not
// part of the portable IAM driver, so the handler type-asserts for it.
type rolePolicyManager interface {
	PutRolePolicy(ctx context.Context, roleName, policyName, policyDocument string) error
	GetRolePolicy(ctx context.Context, roleName, policyName string) (string, error)
	DeleteRolePolicy(ctx context.Context, roleName, policyName string) error
	ListRolePolicies(ctx context.Context, roleName string) ([]string, error)
}

// groupPolicyManager is the AWS-specific group managed- and inline-policy
// surface. It's not part of the portable IAM driver, so the handler
// type-asserts for it.
type groupPolicyManager interface {
	AttachGroupPolicy(ctx context.Context, groupName, policyARN string) error
	DetachGroupPolicy(ctx context.Context, groupName, policyARN string) error
	ListAttachedGroupPolicies(ctx context.Context, groupName string) ([]string, error)
	PutGroupPolicy(ctx context.Context, groupName, policyName, policyDocument string) error
	GetGroupPolicy(ctx context.Context, groupName, policyName string) (string, error)
	DeleteGroupPolicy(ctx context.Context, groupName, policyName string) error
	ListGroupPolicies(ctx context.Context, groupName string) ([]string, error)
}

// userPolicyManager is the AWS-specific inline-user-policy surface. It's not
// part of the portable IAM driver, so the handler type-asserts for it.
type userPolicyManager interface {
	PutUserPolicy(ctx context.Context, userName, policyName, policyDocument string) error
	GetUserPolicy(ctx context.Context, userName, policyName string) (string, error)
	DeleteUserPolicy(ctx context.Context, userName, policyName string) error
	ListUserPolicies(ctx context.Context, userName string) ([]string, error)
}

// defaultAccountID is used when the server was configured without one, so a
// well-formed caller ARN is always available for GetUser with no UserName.
const defaultAccountID = "000000000000"

// Handler serves IAM query-protocol requests.
type Handler struct {
	iam       iamdriver.IAM
	accountID string
}

// New returns an IAM handler backed by drv. accountID is used to synthesize the
// calling user's identity for GetUser requests that omit UserName.
func New(drv iamdriver.IAM, accountID string) *Handler {
	if accountID == "" {
		accountID = defaultAccountID
	}

	return &Handler{iam: drv, accountID: accountID}
}

// Matches returns true if the request looks like an AWS IAM query-protocol
// call (POST + form-encoded body whose Action is one of the known IAM
// operations). Calling ParseForm here caches the parsed form on the request
// so ServeHTTP can use it without re-reading the body.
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
const signingName = "iam"

// Routes declares IAM's query calls. The action is in the form body,
// which the query normalizer parses before routing, so the route is a
// predicate the router tries in declared order.
func (*Handler) Routes() []server.Route {
	return []server.Route{{Service: signingName, Owns: claimsQuery}}
}

// claimsQuery reports whether r, a request whose form is parsed, is an IAM query call.
func claimsQuery(r *http.Request) bool {
	if !awsquery.IsFormPost(r) {
		return false
	}

	_, ok := iamActions[r.Form.Get("Action")]

	return ok
}

// ServeHTTP dispatches on Action. The form has already been parsed by Matches.
//
//nolint:gocyclo,funlen // 34 cases for one-shot dispatch; splitting into sub-routers would add more complexity than the switch.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Form.Get("Action") {
	case "CreateUser":
		h.createUser(w, r)
	case "DeleteUser":
		h.deleteUser(w, r)
	case "GetUser":
		h.getUser(w, r)
	case "ListUsers":
		h.listUsers(w, r)
	case "CreateRole":
		h.createRole(w, r)
	case "DeleteRole":
		h.deleteRole(w, r)
	case "GetRole":
		h.getRole(w, r)
	case "ListRoles":
		h.listRoles(w, r)
	case "UpdateRole":
		h.updateRole(w, r)
	case "UpdateRoleDescription":
		h.updateRoleDescription(w, r)
	case "UpdateAssumeRolePolicy":
		h.updateAssumeRolePolicy(w, r)
	case "CreatePolicy":
		h.createPolicy(w, r)
	case "DeletePolicy":
		h.deletePolicy(w, r)
	case "GetPolicy":
		h.getPolicy(w, r)
	case "ListPolicies":
		h.listPolicies(w, r)
	case "CreatePolicyVersion":
		h.createPolicyVersion(w, r)
	case "GetPolicyVersion":
		h.getPolicyVersion(w, r)
	case "ListPolicyVersions":
		h.listPolicyVersions(w, r)
	case "DeletePolicyVersion":
		h.deletePolicyVersion(w, r)
	case "SetDefaultPolicyVersion":
		h.setDefaultPolicyVersion(w, r)
	case "AttachUserPolicy":
		h.attachUserPolicy(w, r)
	case "DetachUserPolicy":
		h.detachUserPolicy(w, r)
	case "AttachRolePolicy":
		h.attachRolePolicy(w, r)
	case "DetachRolePolicy":
		h.detachRolePolicy(w, r)
	case "ListAttachedUserPolicies":
		h.listAttachedUserPolicies(w, r)
	case "ListAttachedRolePolicies":
		h.listAttachedRolePolicies(w, r)
	case "ListEntitiesForPolicy":
		h.listEntitiesForPolicy(w, r)
	case "CreateGroup":
		h.createGroup(w, r)
	case "DeleteGroup":
		h.deleteGroup(w, r)
	case "GetGroup":
		h.getGroup(w, r)
	case "ListGroups":
		h.listGroups(w, r)
	case "AddUserToGroup":
		h.addUserToGroup(w, r)
	case "RemoveUserFromGroup":
		h.removeUserFromGroup(w, r)
	case "ListGroupsForUser":
		h.listGroupsForUser(w, r)
	case "CreateAccessKey":
		h.createAccessKey(w, r)
	case "DeleteAccessKey":
		h.deleteAccessKey(w, r)
	case "ListAccessKeys":
		h.listAccessKeys(w, r)
	case "UpdateAccessKey":
		h.updateAccessKey(w, r)
	case "CreateInstanceProfile":
		h.createInstanceProfile(w, r)
	case "DeleteInstanceProfile":
		h.deleteInstanceProfile(w, r)
	case "GetInstanceProfile":
		h.getInstanceProfile(w, r)
	case "ListInstanceProfiles":
		h.listInstanceProfiles(w, r)
	case "ListInstanceProfilesForRole":
		h.listInstanceProfilesForRole(w, r)
	case "AddRoleToInstanceProfile":
		h.addRoleToInstanceProfile(w, r)
	case "RemoveRoleFromInstanceProfile":
		h.removeRoleFromInstanceProfile(w, r)
	case "PutRolePolicy":
		h.putRolePolicy(w, r)
	case "GetRolePolicy":
		h.getRolePolicy(w, r)
	case "DeleteRolePolicy":
		h.deleteRolePolicy(w, r)
	case "ListRolePolicies":
		h.listRolePolicies(w, r)
	case "AttachGroupPolicy":
		h.attachGroupPolicy(w, r)
	case "DetachGroupPolicy":
		h.detachGroupPolicy(w, r)
	case "ListAttachedGroupPolicies":
		h.listAttachedGroupPolicies(w, r)
	case "PutGroupPolicy":
		h.putGroupPolicy(w, r)
	case "GetGroupPolicy":
		h.getGroupPolicy(w, r)
	case "DeleteGroupPolicy":
		h.deleteGroupPolicy(w, r)
	case "ListGroupPolicies":
		h.listGroupPolicies(w, r)
	case "PutUserPolicy":
		h.putUserPolicy(w, r)
	case "GetUserPolicy":
		h.getUserPolicy(w, r)
	case "DeleteUserPolicy":
		h.deleteUserPolicy(w, r)
	case "ListUserPolicies":
		h.listUserPolicies(w, r)
	case "TagRole":
		h.tagRole(w, r)
	case "UntagRole":
		h.untagRole(w, r)
	case "ListRoleTags":
		h.listRoleTags(w, r)
	case "TagUser":
		h.tagUser(w, r)
	case "UntagUser":
		h.untagUser(w, r)
	case "ListUserTags":
		h.listUserTags(w, r)
	case "GetAccountAuthorizationDetails":
		h.getAccountAuthorizationDetails(w, r)
	case "CreateServiceLinkedRole":
		h.createServiceLinkedRole(w, r)
	case "PutRolePermissionsBoundary":
		h.putRolePermissionsBoundary(w, r)
	case "DeleteRolePermissionsBoundary":
		h.deleteRolePermissionsBoundary(w, r)
	case "PutUserPermissionsBoundary":
		h.putUserPermissionsBoundary(w, r)
	case "DeleteUserPermissionsBoundary":
		h.deleteUserPermissionsBoundary(w, r)
	case "SimulatePrincipalPolicy":
		h.simulatePrincipalPolicy(w, r)
	case "SimulateCustomPolicy":
		h.simulateCustomPolicy(w, r)
	case "GetAccountSummary":
		h.getAccountSummary(w, r)
	case "GetAccountPasswordPolicy":
		h.getAccountPasswordPolicy(w, r)
	case "UpdateAccountPasswordPolicy":
		h.updateAccountPasswordPolicy(w, r)
	case "DeleteAccountPasswordPolicy":
		h.deleteAccountPasswordPolicy(w, r)
	case "CreateVirtualMFADevice":
		h.createVirtualMFADevice(w, r)
	case "ListMFADevices":
		h.listMFADevices(w, r)
	case "EnableMFADevice":
		h.enableMFADevice(w, r)
	case "DeactivateMFADevice":
		h.deactivateMFADevice(w, r)
	case "DeleteVirtualMFADevice":
		h.deleteVirtualMFADevice(w, r)
	case "ListVirtualMFADevices":
		h.listVirtualMFADevices(w, r)
	default:
		awsquery.WriteXMLError(w, http.StatusBadRequest,
			"InvalidAction", "unknown IAM action: "+r.Form.Get("Action"))
	}
}

// writeErr maps canonical cloudemu errors to IAM XML error responses.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		awsquery.WriteXMLError(w, http.StatusNotFound, notFoundCode(err), msg)
	case cerrors.IsAlreadyExists(err):
		awsquery.WriteXMLError(w, http.StatusConflict, alreadyExistsCode(err), msg)
	case cerrors.IsInvalidArgument(err):
		awsquery.WriteXMLError(w, http.StatusBadRequest, "InvalidInput", msg)
	case cerrors.IsFailedPrecondition(err):
		awsquery.WriteXMLError(w, http.StatusConflict, "DeleteConflict", msg)
	case cerrors.GetCode(err) == cerrors.ResourceExhausted:
		awsquery.WriteXMLError(w, http.StatusConflict, "LimitExceeded", msg)
	default:
		awsquery.WriteXMLError(w, http.StatusInternalServerError, "InternalFailure", msg)
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
