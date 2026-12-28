package vnet

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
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

	codes("writeARMCodeError", func(w http.ResponseWriter, r *http.Request, err error) { azurearm.WriteCErr(w, err) })
	codes("writeDeleteErr", func(w http.ResponseWriter, r *http.Request, err error) { writeDeleteErr(w, err) })
	codes("writeDeleteResult", func(w http.ResponseWriter, r *http.Request, err error) {
		writeDeleteResult(w, r, azurearm.ResourcePath{}, err)
	})
	codes("writeNetResourceErr", func(w http.ResponseWriter, r *http.Request, err error) { writeNetResourceErr(w, "resourceType", err) })
	codes("writePeeringErr", func(w http.ResponseWriter, r *http.Request, err error) {
		writePeeringErr(w, err, "peeringID", "localID", "remoteID")
	})
	codes("writePutChildErr", func(w http.ResponseWriter, r *http.Request, err error) { writePutChildErr(w, err) })
	reason("writeARMCodeError armCodeErr{code=InUseSubnetCannotBeDeleted}", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInUseSubnetCannotBeDeleted, servetest.ErrorGoldenMessage))
	})
	reason("writeARMCodeError armCodeErr{code=NetcfgSubnetRangeOutsideVnet}", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonNetcfgSubnetRangeOutsideVnet, servetest.ErrorGoldenMessage))
	})
	reason("writeARMCodeError armCodeErr{code=NetcfgSubnetRangesOverlap}", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonNetcfgSubnetRangesOverlap, servetest.ErrorGoldenMessage))
	})
	reason("writeARMCodeError AzureRuleError{Code=SecurityRuleConflict}", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.AzureReasonSecurityRuleConflict, servetest.ErrorGoldenMessage))
	})
	reason("writeARMCodeError AzureRuleError{Code=SecurityRuleInvalidPriority}", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.AzureReasonSecurityRuleInvalidPriority, servetest.ErrorGoldenMessage))
	})
	reason("writeARMCodeError AzureRuleError{Code=VnetAddressSpacesOverlap}", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.AzureReasonVnetAddressSpacesOverlap, servetest.ErrorGoldenMessage))
	})
	reason("writePeeringErr armCodeErr{code=InUseSubnetCannotBeDeleted}", func(w http.ResponseWriter, r *http.Request) {
		writePeeringErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInUseSubnetCannotBeDeleted, servetest.ErrorGoldenMessage), "peeringID", "localID", "remoteID")
	})
	reason("writePeeringErr armCodeErr{code=NetcfgSubnetRangeOutsideVnet}", func(w http.ResponseWriter, r *http.Request) {
		writePeeringErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonNetcfgSubnetRangeOutsideVnet, servetest.ErrorGoldenMessage), "peeringID", "localID", "remoteID")
	})
	reason("writePeeringErr armCodeErr{code=NetcfgSubnetRangesOverlap}", func(w http.ResponseWriter, r *http.Request) {
		writePeeringErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonNetcfgSubnetRangesOverlap, servetest.ErrorGoldenMessage), "peeringID", "localID", "remoteID")
	})
	reason("writePeeringErr AzureRuleError{Code=SecurityRuleConflict}", func(w http.ResponseWriter, r *http.Request) {
		writePeeringErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.AzureReasonSecurityRuleConflict, servetest.ErrorGoldenMessage), "peeringID", "localID", "remoteID")
	})
	reason("writePeeringErr AzureRuleError{Code=SecurityRuleInvalidPriority}", func(w http.ResponseWriter, r *http.Request) {
		writePeeringErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.AzureReasonSecurityRuleInvalidPriority, servetest.ErrorGoldenMessage), "peeringID", "localID", "remoteID")
	})
	reason("writePeeringErr AzureRuleError{Code=VnetAddressSpacesOverlap}", func(w http.ResponseWriter, r *http.Request) {
		writePeeringErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.AzureReasonVnetAddressSpacesOverlap, servetest.ErrorGoldenMessage), "peeringID", "localID", "remoteID")
	})
	pair("azurearm.WriteChildNotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteChildNotImplemented(w, new(azurearm.ResourcePath))
	})
	pair("azurearm.WriteError 400 BadRequest", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InUseNatGatewayCannotBeDeleted", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonInUseNatGatewayCannotBeDeleted, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InUseNetworkSecurityGroupCannotBeDeleted", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonInUseNetworkSecurityGroupCannotBeDeleted, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InUseRouteTableCannotBeDeleted", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonInUseRouteTableCannotBeDeleted, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InUseSubnetCannotBeDeleted", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonInUseSubnetCannotBeDeleted, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidCIDRNotation", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidCIDRNotation, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidParameter", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidResourceReference", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidResourceReference, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 NetworkWatcherCountLimitReached", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonNetworkWatcherCountLimitReached, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 NicInUse", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonNicInUse, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 PublicIPAddressCannotBeAssignedToMultipleIpConfigs", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonPublicIPAddressCannotBeAssignedToMultipleIPConfigs, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 PublicIPAddressCannotBeDeleted", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonPublicIPAddressCannotBeDeleted, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 StandardSkuPublicIPAddressesCannotBeDynamic", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonStandardSkuPublicIPAddressesCannotBeDynamic, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 NotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
