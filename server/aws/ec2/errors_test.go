package ec2

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// TestErrorsGolden pins what this package's error writers answer today:
// every cerrors code through each writer that takes an error, every reason,
// exception, sentinel or message keyword a writer tells apart, and every
// explicit (status, code) pair a handler passes to a writer. An F1 commit may
// change only the codes it names; an m-commit changes nothing.
func TestErrorsGolden(t *testing.T) {
	var cases []servetest.ErrorCase

	add := func(section, name string, write func(w http.ResponseWriter, r *http.Request)) {
		cases = append(cases, servetest.ErrorCase{Section: section, Name: name, Write: write})
	}
	codes := func(writer string, write func(w http.ResponseWriter, r *http.Request, err error)) {
		for _, code := range []cerrors.Code{
			cerrors.NotFound, cerrors.AlreadyExists, cerrors.InvalidArgument, cerrors.FailedPrecondition, cerrors.PermissionDenied,
			cerrors.Throttled, cerrors.Internal, cerrors.Unimplemented, cerrors.ResourceExhausted, cerrors.Unavailable,
			cerrors.Unauthenticated, cerrors.Aborted,
		} {
			add(servetest.ErrorSectionCodes, writer+" "+code.String(), func(w http.ResponseWriter, r *http.Request) {
				write(w, r, cerrors.New(code, servetest.ErrorGoldenMessage))
			})
		}
	}
	reason := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionReasons, name, write)
	}
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeASGErr", func(w http.ResponseWriter, r *http.Request, err error) { writeASGErr(w, err) })
	codes("writeAssociateAddressErr", func(w http.ResponseWriter, r *http.Request, err error) { writeAssociateAddressErr(w, err) })
	codes("writeAssociationResult(AssociateIamInstanceProfileResponse, InvalidInstanceID.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeAssociationResult(w, "AssociateIamInstanceProfileResponse", "InvalidInstanceID.NotFound", new(driver.IamInstanceProfileAssociation), err)
	})
	codes("writeAssociationResult(DisassociateIamInstanceProfileResponse, InvalidAssociationID.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeAssociationResult(w, "DisassociateIamInstanceProfileResponse", "InvalidAssociationID.NotFound", new(driver.IamInstanceProfileAssociation), err)
	})
	codes("writeAssociationResult(ReplaceIamInstanceProfileAssociationResponse, InvalidAssociationID.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeAssociationResult(w, "ReplaceIamInstanceProfileAssociationResponse", "InvalidAssociationID.NotFound", new(driver.IamInstanceProfileAssociation), err)
	})
	codes("writeAttachIGWErr", func(w http.ResponseWriter, r *http.Request, err error) { writeAttachIGWErr(w, err) })
	codes("writeClientVPNErr", func(w http.ResponseWriter, r *http.Request, err error) { writeClientVPNErr(w, err) })
	codes("writeCreateNatErr", func(w http.ResponseWriter, r *http.Request, err error) { writeCreateNatErr(w, err) })
	codes("writeCreateRouteErr", func(w http.ResponseWriter, r *http.Request, err error) { writeCreateRouteErr(w, err) })
	codes("writeCreateSGErr", func(w http.ResponseWriter, r *http.Request, err error) { writeCreateSGErr(w, err) })
	codes("writeCreateSubnetErr", func(w http.ResponseWriter, r *http.Request, err error) { writeCreateSubnetErr(w, err) })
	codes("writeDHCPErr", func(w http.ResponseWriter, r *http.Request, err error) { writeDHCPErr(w, err) })
	codes("writeDeleteRouteErr", func(w http.ResponseWriter, r *http.Request, err error) { writeDeleteRouteErr(w, err) })
	codes("writeDetachIGWErr", func(w http.ResponseWriter, r *http.Request, err error) { writeDetachIGWErr(w, err) })
	codes("writeENIAttachErr", func(w http.ResponseWriter, r *http.Request, err error) { writeENIAttachErr(w, err) })
	codes("writeENIDeleteErr", func(w http.ResponseWriter, r *http.Request, err error) { writeENIDeleteErr(w, err) })
	codes("writeENIErr", func(w http.ResponseWriter, r *http.Request, err error) { writeENIErr(w, err) })
	codes("writeEgressOnlyErr", func(w http.ResponseWriter, r *http.Request, err error) { writeEgressOnlyErr(w, err) })
	codes("writeEndpointServiceErr", func(w http.ResponseWriter, r *http.Request, err error) { writeEndpointServiceErr(w, err) })
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	codes("writeErrWithNotFound", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "notFoundCode", "preconditionCode")
	})
	codes("writeErrWithNotFound(AutoScalingGroupNotFound, ResourceInUse)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "AutoScalingGroupNotFound", "ResourceInUse")
	})
	codes("writeErrWithNotFound(InvalidAMIID.NotFound, IncorrectState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidAMIID.NotFound", "IncorrectState")
	})
	codes("writeErrWithNotFound(InvalidAllocationID.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidAllocationID.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidAllocationID.NotFound, InvalidIPAddress.InUse)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidAllocationID.NotFound", "InvalidIPAddress.InUse")
	})
	codes("writeErrWithNotFound(InvalidAssociationID.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidAssociationID.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidClientVpnEndpointId.NotFound, IncorrectState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidClientVpnEndpointId.NotFound", "IncorrectState")
	})
	codes("writeErrWithNotFound(InvalidDhcpOptionID.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidDhcpOptionID.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidEgressOnlyInternetGatewayId.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidEgressOnlyInternetGatewayId.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidFlowLogId.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidFlowLogId.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidGroup.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidGroup.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidInstanceID.NotFound, IncorrectInstanceState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidInstanceID.NotFound", "IncorrectInstanceState")
	})
	codes("writeErrWithNotFound(InvalidInternetGatewayID.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidInternetGatewayID.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidInternetGatewayID.NotFound, Gateway.NotAttached)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidInternetGatewayID.NotFound", "Gateway.NotAttached")
	})
	codes("writeErrWithNotFound(InvalidIpamId.NotFound, IncorrectState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidIpamId.NotFound", "IncorrectState")
	})
	codes("writeErrWithNotFound(InvalidKeyPair.NotFound, IncorrectState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidKeyPair.NotFound", "IncorrectState")
	})
	codes("writeErrWithNotFound(InvalidLaunchTemplateId.NotFound, IncorrectState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidLaunchTemplateId.NotFound", "IncorrectState")
	})
	codes("writeErrWithNotFound(InvalidNetworkAclID.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidNetworkAclID.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidNetworkInterfaceID.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidNetworkInterfaceID.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidPlacementGroup.Unknown, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidPlacementGroup.Unknown", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidPrefixListID.NotFound, IncorrectState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidPrefixListID.NotFound", "IncorrectState")
	})
	codes("writeErrWithNotFound(InvalidReservedInstancesId.NotFound, IncorrectReservedInstancesState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidReservedInstancesId.NotFound", "IncorrectReservedInstancesState")
	})
	codes("writeErrWithNotFound(InvalidRoute.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidRoute.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidRouteTableID.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidRouteTableID.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidSnapshot.NotFound, IncorrectState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidSnapshot.NotFound", "IncorrectState")
	})
	codes("writeErrWithNotFound(InvalidSpotInstanceRequestID.NotFound, IncorrectState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidSpotInstanceRequestID.NotFound", "IncorrectState")
	})
	codes("writeErrWithNotFound(InvalidSubnetID.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidSubnetID.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidTransitGatewayID.NotFound, IncorrectState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidTransitGatewayID.NotFound", "IncorrectState")
	})
	codes("writeErrWithNotFound(InvalidVolume.NotFound, IncorrectState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidVolume.NotFound", "IncorrectState")
	})
	codes("writeErrWithNotFound(InvalidVpcEndpointId.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidVpcEndpointId.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidVpcEndpointServiceId.NotFound, IncorrectState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidVpcEndpointServiceId.NotFound", "IncorrectState")
	})
	codes("writeErrWithNotFound(InvalidVpcID.NotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidVpcID.NotFound", "DependencyViolation")
	})
	codes("writeErrWithNotFound(InvalidVpcPeeringConnectionID.NotFound, InvalidStateTransition)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidVpcPeeringConnectionID.NotFound", "InvalidStateTransition")
	})
	codes("writeErrWithNotFound(InvalidVpnGatewayID.NotFound, IncorrectState)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "InvalidVpnGatewayID.NotFound", "IncorrectState")
	})
	codes("writeErrWithNotFound(NatGatewayNotFound, DependencyViolation)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeErrWithNotFound(w, err, "NatGatewayNotFound", "DependencyViolation")
	})
	codes("writeFlowLogErr", func(w http.ResponseWriter, r *http.Request, err error) { writeFlowLogErr(w, err) })
	codes("writeIGWErr", func(w http.ResponseWriter, r *http.Request, err error) { writeIGWErr(w, err) })
	codes("writeIPAMErr", func(w http.ResponseWriter, r *http.Request, err error) { writeIPAMErr(w, err) })
	codes("writeImageErr", func(w http.ResponseWriter, r *http.Request, err error) { writeImageErr(w, err) })
	codes("writeInvalidVPCIfMissing", func(w http.ResponseWriter, r *http.Request, err error) { writeInvalidVPCIfMissing(w, err) })
	codes("writeKeyPairErr", func(w http.ResponseWriter, r *http.Request, err error) { writeKeyPairErr(w, err) })
	codes("writeLaunchTemplateErr", func(w http.ResponseWriter, r *http.Request, err error) { writeLaunchTemplateErr(w, err) })
	codes("writeNatErr", func(w http.ResponseWriter, r *http.Request, err error) { writeNatErr(w, err) })
	codes("writeNetworkACLAssocErr", func(w http.ResponseWriter, r *http.Request, err error) { writeNetworkACLAssocErr(w, err) })
	codes("writeNetworkACLEntryErr", func(w http.ResponseWriter, r *http.Request, err error) { writeNetworkACLEntryErr(w, err) })
	codes("writeNetworkACLErr", func(w http.ResponseWriter, r *http.Request, err error) { writeNetworkACLErr(w, err) })
	codes("writeNetworkInsightsErr(InvalidNetworkInsightsAccessScopeAnalysisId.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeNetworkInsightsErr(w, err, "InvalidNetworkInsightsAccessScopeAnalysisId.NotFound")
	})
	codes("writeNetworkInsightsErr(InvalidNetworkInsightsAccessScopeId.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeNetworkInsightsErr(w, err, "InvalidNetworkInsightsAccessScopeId.NotFound")
	})
	codes("writeNetworkInsightsErr(InvalidNetworkInsightsAnalysisId.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeNetworkInsightsErr(w, err, "InvalidNetworkInsightsAnalysisId.NotFound")
	})
	codes("writeNetworkInsightsErr(InvalidNetworkInsightsPathId.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeNetworkInsightsErr(w, err, "InvalidNetworkInsightsPathId.NotFound")
	})
	codes("writePeeringErr", func(w http.ResponseWriter, r *http.Request, err error) { writePeeringErr(w, err) })
	codes("writePlacementGroupErr", func(w http.ResponseWriter, r *http.Request, err error) { writePlacementGroupErr(w, err) })
	codes("writePrefixListErr", func(w http.ResponseWriter, r *http.Request, err error) { writePrefixListErr(w, err) })
	codes("writeRIErr", func(w http.ResponseWriter, r *http.Request, err error) { writeRIErr(w, err) })
	codes("writeRegisterImageErr", func(w http.ResponseWriter, r *http.Request, err error) { writeRegisterImageErr(w, err) })
	codes("writeReplaceRouteErr", func(w http.ResponseWriter, r *http.Request, err error) { writeReplaceRouteErr(w, err) })
	codes("writeRouteTableErr", func(w http.ResponseWriter, r *http.Request, err error) { writeRouteTableErr(w, err) })
	codes("writeSGErr", func(w http.ResponseWriter, r *http.Request, err error) { writeSGErr(w, err) })
	codes("writeSGRuleErr", func(w http.ResponseWriter, r *http.Request, err error) { writeSGRuleErr(w, err) })
	codes("writeSnapshotErr", func(w http.ResponseWriter, r *http.Request, err error) { writeSnapshotErr(w, err) })
	codes("writeSpotErr", func(w http.ResponseWriter, r *http.Request, err error) { writeSpotErr(w, err) })
	codes("writeSubnetErr", func(w http.ResponseWriter, r *http.Request, err error) { writeSubnetErr(w, err) })
	codes("writeTGWErr", func(w http.ResponseWriter, r *http.Request, err error) { writeTGWErr(w, err) })
	codes("writeTrafficMirrorErr(InvalidTrafficMirrorFilterId.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeTrafficMirrorErr(w, err, "InvalidTrafficMirrorFilterId.NotFound")
	})
	codes("writeTrafficMirrorErr(InvalidTrafficMirrorFilterRuleId.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeTrafficMirrorErr(w, err, "InvalidTrafficMirrorFilterRuleId.NotFound")
	})
	codes("writeTrafficMirrorErr(InvalidTrafficMirrorSessionId.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeTrafficMirrorErr(w, err, "InvalidTrafficMirrorSessionId.NotFound")
	})
	codes("writeTrafficMirrorErr(InvalidTrafficMirrorTargetId.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeTrafficMirrorErr(w, err, "InvalidTrafficMirrorTargetId.NotFound")
	})
	codes("writeVPCBPAErr", func(w http.ResponseWriter, r *http.Request, err error) { writeVPCBPAErr(w, err, "notFoundCode") })
	codes("writeVPCBPAErr(InvalidVpcBlockPublicAccessExclusionId.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeVPCBPAErr(w, err, "InvalidVpcBlockPublicAccessExclusionId.NotFound")
	})
	codes("writeVPCBPAErr(InvalidVpcBlockPublicAccessOptions.NotFound)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeVPCBPAErr(w, err, "InvalidVpcBlockPublicAccessOptions.NotFound")
	})
	codes("writeVPCEndpointErr", func(w http.ResponseWriter, r *http.Request, err error) { writeVPCEndpointErr(w, err) })
	codes("writeVPCErr", func(w http.ResponseWriter, r *http.Request, err error) { writeVPCErr(w, err) })
	codes("writeVPNErr", func(w http.ResponseWriter, r *http.Request, err error) { writeVPNErr(w, err) })
	codes("writeVolumeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeVolumeErr(w, err) })
	reason("writeAssociateAddressErr NotFound \"network interface\"", func(w http.ResponseWriter, r *http.Request) {
		writeAssociateAddressErr(w, cerrors.New(cerrors.NotFound, "network interface"))
	})
	reason("writeCreateNatErr NotFound \"InvalidAllocationID.NotFound:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.NotFound, "InvalidAllocationID.NotFound:"))
	})
	reason("writeCreateNatErr AlreadyExists \"InvalidAllocationID.NotFound:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.AlreadyExists, "InvalidAllocationID.NotFound:"))
	})
	reason("writeCreateNatErr InvalidArgument \"InvalidAllocationID.NotFound:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.InvalidArgument, "InvalidAllocationID.NotFound:"))
	})
	reason("writeCreateNatErr FailedPrecondition \"InvalidAllocationID.NotFound:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.FailedPrecondition, "InvalidAllocationID.NotFound:"))
	})
	reason("writeCreateNatErr PermissionDenied \"InvalidAllocationID.NotFound:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.PermissionDenied, "InvalidAllocationID.NotFound:"))
	})
	reason("writeCreateNatErr Throttled \"InvalidAllocationID.NotFound:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.Throttled, "InvalidAllocationID.NotFound:"))
	})
	reason("writeCreateNatErr Internal \"InvalidAllocationID.NotFound:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.Internal, "InvalidAllocationID.NotFound:"))
	})
	reason("writeCreateNatErr Unimplemented \"InvalidAllocationID.NotFound:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.Unimplemented, "InvalidAllocationID.NotFound:"))
	})
	reason("writeCreateNatErr ResourceExhausted \"InvalidAllocationID.NotFound:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.ResourceExhausted, "InvalidAllocationID.NotFound:"))
	})
	reason("writeCreateNatErr Unavailable \"InvalidAllocationID.NotFound:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.Unavailable, "InvalidAllocationID.NotFound:"))
	})
	reason("writeCreateNatErr Unauthenticated \"InvalidAllocationID.NotFound:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.Unauthenticated, "InvalidAllocationID.NotFound:"))
	})
	reason("writeCreateNatErr Aborted \"InvalidAllocationID.NotFound:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.Aborted, "InvalidAllocationID.NotFound:"))
	})
	reason("writeCreateNatErr NotFound \"MissingParameter:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.NotFound, "MissingParameter:"))
	})
	reason("writeCreateNatErr AlreadyExists \"MissingParameter:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.AlreadyExists, "MissingParameter:"))
	})
	reason("writeCreateNatErr InvalidArgument \"MissingParameter:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.InvalidArgument, "MissingParameter:"))
	})
	reason("writeCreateNatErr FailedPrecondition \"MissingParameter:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.FailedPrecondition, "MissingParameter:"))
	})
	reason("writeCreateNatErr PermissionDenied \"MissingParameter:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.PermissionDenied, "MissingParameter:"))
	})
	reason("writeCreateNatErr Throttled \"MissingParameter:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.Throttled, "MissingParameter:"))
	})
	reason("writeCreateNatErr Internal \"MissingParameter:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.Internal, "MissingParameter:"))
	})
	reason("writeCreateNatErr Unimplemented \"MissingParameter:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.Unimplemented, "MissingParameter:"))
	})
	reason("writeCreateNatErr ResourceExhausted \"MissingParameter:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.ResourceExhausted, "MissingParameter:"))
	})
	reason("writeCreateNatErr Unavailable \"MissingParameter:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.Unavailable, "MissingParameter:"))
	})
	reason("writeCreateNatErr Unauthenticated \"MissingParameter:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.Unauthenticated, "MissingParameter:"))
	})
	reason("writeCreateNatErr Aborted \"MissingParameter:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.Aborted, "MissingParameter:"))
	})
	reason("writeCreateNatErr NotFound \"subnet\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateNatErr(w, cerrors.New(cerrors.NotFound, "subnet"))
	})
	reason("writeCreateSGErr missingParamError{name=cidrIp}", func(w http.ResponseWriter, r *http.Request) { writeCreateSGErr(w, &missingParamError{name: "cidrIp"}) })
	reason("writeCreateSGErr NotFound \"vpc \"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateSGErr(w, cerrors.New(cerrors.NotFound, "vpc "))
	})
	reason("writeCreateSubnetErr InvalidArgument \"InvalidSubnet.Range:\"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateSubnetErr(w, cerrors.New(cerrors.InvalidArgument, "InvalidSubnet.Range:"))
	})
	reason("writeCreateSubnetErr NotFound \"vpc \"", func(w http.ResponseWriter, r *http.Request) {
		writeCreateSubnetErr(w, cerrors.New(cerrors.NotFound, "vpc "))
	})
	reason("writeDeleteRouteErr NotFound \"not found in route table\"", func(w http.ResponseWriter, r *http.Request) {
		writeDeleteRouteErr(w, cerrors.New(cerrors.NotFound, "not found in route table"))
	})
	reason("writeENIAttachErr FailedPrecondition \"is already attached to instance\"", func(w http.ResponseWriter, r *http.Request) {
		writeENIAttachErr(w, cerrors.New(cerrors.FailedPrecondition, "is already attached to instance"))
	})
	reason("writeENIDeleteErr FailedPrecondition \"is currently in use and cannot be deleted\"", func(w http.ResponseWriter, r *http.Request) {
		writeENIDeleteErr(w, cerrors.New(cerrors.FailedPrecondition, "is currently in use and cannot be deleted"))
	})
	reason("writeInvalidVPCIfMissing NotFound \"vpc \"", func(w http.ResponseWriter, r *http.Request) {
		writeInvalidVPCIfMissing(w, cerrors.New(cerrors.NotFound, "vpc "))
	})
	reason("writeNetworkACLAssocErr NotFound \"network ACL association\"", func(w http.ResponseWriter, r *http.Request) {
		writeNetworkACLAssocErr(w, cerrors.New(cerrors.NotFound, "network ACL association"))
	})
	reason("writeNetworkACLEntryErr NotFound \"not found in network ACL\"", func(w http.ResponseWriter, r *http.Request) {
		writeNetworkACLEntryErr(w, cerrors.New(cerrors.NotFound, "not found in network ACL"))
	})
	reason("writeSGErr missingParamError{name=cidrIp}", func(w http.ResponseWriter, r *http.Request) { writeSGErr(w, &missingParamError{name: "cidrIp"}) })
	reason("writeSGRuleErr missingParamError{name=cidrIp}", func(w http.ResponseWriter, r *http.Request) { writeSGRuleErr(w, &missingParamError{name: "cidrIp"}) })
	reason("writeSGRuleErr NotFound \"rule\"", func(w http.ResponseWriter, r *http.Request) { writeSGRuleErr(w, cerrors.New(cerrors.NotFound, "rule")) })
	reason("writeVPCErr InvalidArgument \"InvalidVpcRange:\"", func(w http.ResponseWriter, r *http.Request) {
		writeVPCErr(w, cerrors.New(cerrors.InvalidArgument, "InvalidVpcRange:"))
	})
	pair("Handler.WriteAccessDenied", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).WriteAccessDenied(w, r, servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteErrorResponse 400 http://autoscaling.amazonaws.com/doc/2011-01-01/ Sender InvalidAction", func(w http.ResponseWriter, r *http.Request) {
		writeASGErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 Client.CannotDelete", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "Client.CannotDelete", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 IncorrectInstanceState", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidAMIName.Duplicate", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "InvalidAMIName.Duplicate", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidAction", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidAllocationID.NotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "InvalidAllocationID.NotFound", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidAttachment.NotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "InvalidAttachment.NotFound", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidGroup.Duplicate", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "InvalidGroup.Duplicate", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidInstanceID.NotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "InvalidInstanceID.NotFound", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidInstanceType", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidInstanceType", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidKeyPair.Duplicate", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "InvalidKeyPair.Duplicate", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidLaunchTemplateName.AlreadyExistsException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "InvalidLaunchTemplateName.AlreadyExistsException",
			servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidNetworkAclEntry.NotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErrWithNotFound(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), "InvalidNetworkAclEntry.NotFound", "DependencyViolation")
	})
	pair("awsquery.WriteEC2Error 400 InvalidNetworkAclID.NotFound", func(w http.ResponseWriter, r *http.Request) {
		writeNetworkACLErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidNetworkInterface.InUse", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidNetworkInterface.InUse", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidNetworkInterfaceID.NotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "InvalidNetworkInterfaceID.NotFound", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidParameterCombination", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidParameterCombination", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidParameterValue", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidPermission.Duplicate", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "InvalidPermission.Duplicate", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidPlacementGroup.Duplicate", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "InvalidPlacementGroup.Duplicate", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidRequest", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidRequest", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidRoute.NotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "InvalidRoute.NotFound", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidRouteTableID.NotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "InvalidRouteTableID.NotFound", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidSecurityGroupRuleId.NotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "InvalidSecurityGroupRuleId.NotFound", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidSnapshot.InUse", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidSnapshot.InUse", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidSubnet.Conflict", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidSubnet.Conflict", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidSubnet.Range", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidSubnet.Range", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidSubnetID.NotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "InvalidSubnetID.NotFound", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidVolume.ZoneMismatch", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidVolume.ZoneMismatch", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidVpcID.NotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "InvalidVpcID.NotFound", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 InvalidVpcRange", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidVpcRange", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 MissingParameter", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MissingParameter", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 NetworkAclEntryAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeNetworkACLEntryErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 OperationNotPermitted", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "OperationNotPermitted", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 Resource.AlreadyAssociated", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "Resource.AlreadyAssociated", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 ResourceAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 RouteAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "RouteAlreadyExists", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 TagLimitExceeded", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "TagLimitExceeded", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 ValidationError", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteEC2CErr(w, asgErrorTable(), cerrors.NewReason(cerrors.InvalidArgument, "ValidationError", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 400 VolumeInUse", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "VolumeInUse", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 403 AccessDenied", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.PermissionDenied, "AccessDenied", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 403 UnauthorizedOperation", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.PermissionDenied, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteEC2Error 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("writeUnsupportedENI", func(w http.ResponseWriter, r *http.Request) { writeUnsupportedENI(w) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
