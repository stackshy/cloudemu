package disks

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// update handles PATCH .../disks/{name} (armcompute DisksClient.BeginUpdate).
// The body is a DiskUpdate: every field is optional and only the supplied ones
// change. Like CreateOrUpdate it answers 202 + Azure-AsyncOperation, and the
// SDK poller's final GET reads the updated disk. The merge and Azure's rules
// (grow-only, SKU conversion, performance tier, attached disk, active SAS) run
// in the provider, so the Go library and serve behave the same.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) update(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "missing resourceGroups segment"))
		return
	}

	patcher, ok := h.compute.(computedriver.AzureDiskPatcher)
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "disk update not supported"))
		return
	}

	existing, err := h.find(r.Context(), rp)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var req diskUpdateRequest

	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	vol, err := patcher.PatchVolume(r.Context(), existing.ID, toDiskPatch(&req))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeDiskAsync(w, r, h.toDiskResponse(r.Context(), vol, rp, ""))
}

// toDiskPatch maps a DiskUpdate body onto the provider's partial update.
// sku.tier is read-only in the ARM contract (it follows sku.name) and is
// ignored; the performance tier is properties.tier.
func toDiskPatch(req *diskUpdateRequest) computedriver.AzureDiskPatch {
	patch := computedriver.AzureDiskPatch{Tags: req.Tags}

	if req.SKU != nil && req.SKU.Name != "" {
		name := req.SKU.Name
		patch.VolumeType = &name
	}

	if p := req.Properties; p != nil {
		patch.Size = p.DiskSizeGB
		patch.Tier = p.Tier
		patch.IOPS = p.DiskIOPSReadWrite
		patch.Throughput = p.DiskMBpsReadWrite
	}

	return patch
}
