package vpc

import (
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// checkNetworkModeUnchanged rejects a patch that tries to flip the subnet
// mode: it is fixed at insert, and only switchToCustomMode changes it.
func checkNetworkModeUnchanged(w http.ResponseWriter, req *networkRequest, tags map[string]string) bool {
	if req.AutoCreateSubnetworks == nil || *req.AutoCreateSubnetworks == (tags[autoSubnetTag] == trueValue) {
		return true
	}

	writeInvalidField(w, "resource.autoCreateSubnetworks", strconv.FormatBool(*req.AutoCreateSubnetworks),
		"The subnet mode of a network cannot be changed by patch; use switchToCustomMode.")

	return false
}

// switchToCustomMode serves networks.switchToCustomMode: an auto mode network
// becomes custom mode. Its subnetworks stay, as ordinary subnetworks, so
// deleting the network no longer removes them.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) switchToCustomMode(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	v, err := findNetByName(r.Context(), h.net, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if v.Tags[autoSubnetTag] != trueValue {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument,
			"Invalid value for field 'network': '"+rp.ResourceName+"'. The network is not an auto mode network."))

		return
	}

	subnets, err := h.net.DescribeSubnets(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	for i := range subnets {
		if subnets[i].VPCID == v.ID && subnets[i].Tags[netdriver.GCPAutoSubnetTag] == trueValue {
			if err := h.net.RemoveSubnetTags(r.Context(), subnets[i].ID, []string{netdriver.GCPAutoSubnetTag}); err != nil {
				gcprest.WriteCErr(w, err)
				return
			}
		}
	}

	if err := h.net.RemoveVPCTags(r.Context(), v.ID, []string{autoSubnetTag}); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}
