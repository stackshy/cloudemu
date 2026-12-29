package filestore

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// createInstance handles POST .../instances?instanceId={i}: Create (LRO).
func (h *Handler) createInstance(w http.ResponseWriter, r *http.Request, rt route) {
	var body instanceRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	rt.name = r.URL.Query().Get("instanceId")

	_, err := h.fs.CreateInstance(r.Context(), buildConfig(rt.instance(), &body))
	writeOperation(w, r, err)
}

// getInstance handles GET .../instances/{i}: Get.
func (h *Handler) getInstance(w http.ResponseWriter, r *http.Request, rt route) {
	inst, err := h.fs.GetInstance(r.Context(), rt.instance())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toJSON(inst))
}

// listInstances handles GET .../instances: List, scoped to (project, location).
func (h *Handler) listInstances(w http.ResponseWriter, r *http.Request, rt route) {
	instances, err := h.fs.ListInstances(r.Context(), rt.parent())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	out := make([]instanceJSON, 0, len(instances))
	for i := range instances {
		out = append(out, toJSON(&instances[i]))
	}

	gcprest.WriteJSON(w, http.StatusOK, listInstancesResponse{Instances: out})
}

// patchInstance handles PATCH .../instances/{i}?updateMask=: Update (LRO).
func (h *Handler) patchInstance(w http.ResponseWriter, r *http.Request, rt route) {
	var body instanceRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	patch := buildPatch(r.URL.Query().Get("updateMask"), &body)

	_, err := h.fs.UpdateInstance(r.Context(), rt.instance(), &patch)
	writeOperation(w, r, err)
}

// deleteInstance handles DELETE .../instances/{i}: Delete (LRO).
func (h *Handler) deleteInstance(w http.ResponseWriter, r *http.Request, rt route) {
	writeOperation(w, r, h.fs.DeleteInstance(r.Context(), rt.instance()))
}

// restoreInstance handles POST .../instances/{i}:restore: Restore (LRO).
func (h *Handler) restoreInstance(w http.ResponseWriter, r *http.Request, rt route) {
	var body restoreRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	_, err := h.fs.RestoreInstance(r.Context(), driver.RestoreConfig{
		Name: rt.instance(), FileShare: body.FileShare, SourceBackup: body.SourceBackup,
	})
	writeOperation(w, r, err)
}

// writeOperation answers a mutation with the operation the call recorded, or
// with err.
func writeOperation(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op, _ := opdriver.SlotFrom(r.Context()).Operation()

	response, metadata, err := OperationRenderer{}.RenderOperationResult(&op)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, gcprest.LongRunning(&op, response, metadata))
}

// buildConfig turns a create body into a driver config.
func buildConfig(name string, req *instanceRequest) *driver.InstanceConfig {
	tier, _, _ := req.Tier.normalize(tierNames)
	if tier == tierNames[0] {
		tier = ""
	}

	return &driver.InstanceConfig{
		Name:        name,
		Description: req.Description,
		Tier:        tier,
		Labels:      req.Labels,
		FileShares:  buildFileShares(req.FileShares),
		Networks:    buildNetworks(req.Networks),
		Etag:        req.Etag,
		KMSKeyName:  req.KmsKeyName,
	}
}

func buildFileShares(in []fileShareReq) []driver.FileShare {
	out := make([]driver.FileShare, 0, len(in))

	for i := range in {
		fs := &in[i]
		out = append(out, driver.FileShare{
			Name:             fs.Name,
			CapacityGb:       int64(fs.CapacityGb),
			SourceBackup:     fs.SourceBackup,
			NFSExportOptions: buildNfsOptions(fs.NfsExportOptions),
		})
	}

	return out
}

func buildNfsOptions(in []nfsExportReq) []driver.NFSExport {
	out := make([]driver.NFSExport, 0, len(in))

	for i := range in {
		o := &in[i]
		out = append(out, driver.NFSExport{
			IPRanges:   o.IPRanges,
			Network:    o.Network,
			AccessMode: enumName(o.AccessMode, accessModeNames),
			SquashMode: enumName(o.SquashMode, squashModeNames),
			AnonUID:    int64(o.AnonUID),
			AnonGID:    int64(o.AnonGID),
		})
	}

	return out
}

func buildNetworks(in []networkReq) []driver.Network {
	out := make([]driver.Network, 0, len(in))

	for i := range in {
		n := &in[i]

		modes := make([]string, 0, len(n.Modes))
		for _, e := range n.Modes {
			modes = append(modes, e.name(addressModeNames))
		}

		out = append(out, driver.Network{
			Network:         n.Network,
			Modes:           modes,
			ReservedIPRange: n.ReservedIPRange,
			ConnectMode:     enumName(n.ConnectMode, connectModeNames),
		})
	}

	return out
}

// enumName resolves an optional enum. It is empty when the field is absent or
// has the unspecified value, which leaves the default to the provider.
func enumName(e rawEnum, names map[int32]string) string {
	if !e.set {
		return ""
	}

	name := e.name(names)
	if name == names[0] {
		return ""
	}

	return name
}

// buildPatch turns a masked patch body into an driver.InstancePatch.
func buildPatch(mask string, req *instanceRequest) driver.InstancePatch {
	patch := driver.InstancePatch{}

	if maskHas(mask, "description") {
		patch.Description, patch.SetDescription = req.Description, true
	}

	if maskHas(mask, "labels") {
		patch.Labels, patch.SetLabels = req.Labels, true
	}

	if maskHas(mask, "fileShares", "file_shares") {
		patch.FileShares, patch.SetFileShares = buildFileShares(req.FileShares), true
	}

	return patch
}

// maskHas reports whether an update mask names any of the given field aliases.
// An empty mask means "update every field present in the body".
func maskHas(mask string, fields ...string) bool {
	if strings.TrimSpace(mask) == "" {
		return true
	}

	for _, f := range strings.Split(mask, ",") {
		f = strings.TrimSpace(f)
		for _, want := range fields {
			if f == want {
				return true
			}
		}
	}

	return false
}
