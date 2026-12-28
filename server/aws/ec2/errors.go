package ec2

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// writeErr writes an error of the instance operations. The other operations use
// writeErrWithNotFound to name their own resource, such as InvalidVpcID.NotFound.
func writeErr(w http.ResponseWriter, err error) {
	writeErrWithNotFound(w, err, codeInvalidInstanceID, "IncorrectInstanceState")
}

// writeErrWithNotFound writes err with the NotFound and FailedPrecondition
// codes of the caller's resource type.
func writeErrWithNotFound(w http.ResponseWriter, err error, notFoundCode, preconditionCode string) {
	awsquery.WriteEC2CErr(w, errorTable(notFoundCode, preconditionCode), err)
}

// errorTable holds the EC2 error codes of one resource type.
func errorTable(notFoundCode, preconditionCode string) wire.Table[awsquery.Entry] {
	return awsquery.EC2Errors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Code: notFoundCode},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: preconditionCode},
	}, Reasons: requestReasons()})
}

// Codes that several handlers pick.
const (
	codeAllocationNotFound        = "InvalidAllocationID.NotFound"
	codeInternetGatewayNotFound   = "InvalidInternetGatewayID.NotFound"
	codeNatGatewayNotFound        = "InvalidNatGatewayID.NotFound"
	codeSecurityGroupRuleNotFound = "InvalidSecurityGroupRuleId.NotFound"
	codeSubnetNotFound            = "InvalidSubnetID.NotFound"
	codeTagKeyMalformed           = "InvalidTagKey.Malformed"
	codeVpcPeeringNotFound        = "InvalidVpcPeeringConnectionID.NotFound"
	codeVpcNotFound               = "InvalidVpcID.NotFound"
)

// requestReasons holds the codes a handler picks itself: it knows which resource
// or parameter of the request is wrong.
func requestReasons() map[string]awsquery.Entry {
	denied := awsquery.EC2Errors().Codes[cerrors.PermissionDenied].Status

	return awsquery.Reasons(map[int][]string{
		http.StatusBadRequest: {
			codeInvalidInstanceID, codeTagLengthExceeded, codeTagLimitExceeded, "Client.CannotDelete", "InvalidAMIName.Duplicate",
			codeAllocationNotFound, "InvalidAttachment.NotFound", "InvalidGroup.Duplicate", "InvalidInstanceType",
			codeInternetGatewayNotFound, "InvalidKeyPair.Duplicate", "InvalidLaunchTemplateName.AlreadyExistsException",
			"InvalidLaunchTemplateId.NotFound", "InvalidLaunchTemplateName.NotFoundException", "InvalidPermission.NotFound",
			codeNatGatewayNotFound, "InvalidNetworkInterface.InUse", codeInvalidNetworkInterfaceID,
			"InvalidParameterCombination", "InvalidPermission.Duplicate", "InvalidPlacementGroup.Duplicate", "InvalidRequest",
			"InvalidRoute.NotFound", "InvalidRouteTableID.NotFound", codeSecurityGroupRuleNotFound, "InvalidSnapshot.InUse",
			"InvalidSubnet.Conflict", "InvalidSubnet.Range", codeSubnetNotFound, codeTagKeyMalformed,
			"InvalidVolume.ZoneMismatch", codeVpcNotFound, codeVpcPeeringNotFound, "InvalidVpcRange",
			"MissingParameter", "OperationNotPermitted", "Resource.AlreadyAssociated", "RouteAlreadyExists", "VolumeInUse",
		},
		denied: {"AccessDenied"},
	})
}

// writeASGErr writes an error of the Auto Scaling operations, which speak
// awsQuery. The driver's FailedPrecondition is a delete blocked by live
// instances (no ForceDelete).
func writeASGErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, asgNamespace, asgErrorTable(), err)
}

// codeValidationError answers an Auto Scaling request without a launch source.
const codeValidationError = "ValidationError"

// asgErrorTable holds the Auto Scaling error codes.
// https://docs.aws.amazon.com/autoscaling/ec2/APIReference/CommonErrors.html
func asgErrorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Code: "AutoScalingGroupNotFound"},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Code: "ResourceAlreadyExists"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: "InvalidParameterValue"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: "ResourceInUse"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Code: "InternalError"},
	}, Reasons: awsquery.Reasons(map[int][]string{http.StatusBadRequest: {codeValidationError}})})
}

// writeNetworkACLErr writes an error of the network ACL operations.
func writeNetworkACLErr(w http.ResponseWriter, err error) {
	writeErrWithNotFound(w, err, codeNetworkACLNotFound, codeDependencyViolation)
}

// The network ACL codes. A missing entry or association of an existing ACL has
// its own code.
const (
	codeNetworkACLNotFound      = "InvalidNetworkAclID.NotFound"
	codeNetworkACLEntryNotFound = "InvalidNetworkAclEntry.NotFound"
	codeACLAssociationNotFound  = "InvalidAssociationID.NotFound"
	codeDependencyViolation     = "DependencyViolation"
)

// writeNetworkACLEntryErr writes an error of the create, replace and delete
// entry operations. A taken (ruleNumber, egress) is
// NetworkAclEntryAlreadyExists.
func writeNetworkACLEntryErr(w http.ResponseWriter, err error) {
	notFound := codeNetworkACLNotFound
	if strings.Contains(err.Error(), "not found in network ACL") {
		notFound = codeNetworkACLEntryNotFound
	}

	awsquery.WriteEC2CErr(w, aclEntryErrorTable(notFound), err)
}

// aclEntryErrorTable holds the codes of the network ACL entry operations.
func aclEntryErrorTable(notFoundCode string) wire.Table[awsquery.Entry] {
	return errorTable(notFoundCode, codeDependencyViolation).With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.AlreadyExists: {Status: http.StatusBadRequest, Code: "NetworkAclEntryAlreadyExists"},
	}})
}

// writeNetworkACLAssocErr writes an error of ReplaceNetworkAclAssociation. The
// missing resource is the association or the ACL. The fixed phrase tells them
// apart: the message of a missing ACL quotes the id the caller sent, so an id
// can not forge it.
func writeNetworkACLAssocErr(w http.ResponseWriter, err error) {
	notFound := codeNetworkACLNotFound
	if strings.Contains(err.Error(), "network ACL association") {
		notFound = codeACLAssociationNotFound
	}

	writeErrWithNotFound(w, err, notFound, codeDependencyViolation)
}

// codecOf returns the codec of the API r calls: Auto Scaling's for one of its
// actions, else EC2's.
func codecOf(r *http.Request) server.Codec {
	if autoScalingRoutes[r.FormValue("Action")] != nil {
		return awsquery.Query(asgNamespace, asgErrorTable())
	}

	return awsquery.EC2(awsquery.EC2Errors())
}
