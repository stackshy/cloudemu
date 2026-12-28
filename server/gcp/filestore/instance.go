package filestore

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// createInstance handles POST .../instances?instanceId={i}: Create (LRO).
func (h *Handler) createInstance(w http.ResponseWriter, r *http.Request, rt route) {
	instanceID := r.URL.Query().Get("instanceId")
	if instanceID == "" {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "instanceId query parameter is required"))
		return
	}

	var body instanceRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	rt.name = instanceID

	cfg, ok := buildConfig(w, rt.instance(), &body)
	if !ok {
		return
	}

	_, err := h.fs.CreateInstance(r.Context(), cfg)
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

	patch, ok := buildPatch(w, r.URL.Query().Get("updateMask"), &body)
	if !ok {
		return
	}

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

// buildConfig turns a create body into a driver config. An enum token it does
// not know is written as an error, except a tier: the provider rejects an
// empty one.
func buildConfig(w http.ResponseWriter, name string, req *instanceRequest) (*driver.InstanceConfig, bool) {
	tier, _, _ := req.Tier.normalize(tierNames)
	if tier == tierNames[0] {
		tier = ""
	}

	shares, ok := buildFileShares(w, req.FileShares)
	if !ok {
		return nil, false
	}

	networks, ok := buildNetworks(w, req.Networks)
	if !ok {
		return nil, false
	}

	return &driver.InstanceConfig{
		Name:        name,
		Description: req.Description,
		Tier:        tier,
		Labels:      req.Labels,
		FileShares:  shares,
		Networks:    networks,
		Etag:        req.Etag,
		KMSKeyName:  req.KmsKeyName,
	}, true
}

func buildFileShares(w http.ResponseWriter, in []fileShareReq) ([]driver.FileShare, bool) {
	out := make([]driver.FileShare, 0, len(in))

	for i := range in {
		fs := &in[i]

		opts, ok := buildNfsOptions(w, fs.NfsExportOptions)
		if !ok {
			return nil, false
		}

		out = append(out, driver.FileShare{
			Name:             fs.Name,
			CapacityGb:       int64(fs.CapacityGb),
			SourceBackup:     fs.SourceBackup,
			NFSExportOptions: opts,
		})
	}

	return out, true
}

func buildNfsOptions(w http.ResponseWriter, in []nfsExportReq) ([]driver.NFSExport, bool) {
	out := make([]driver.NFSExport, 0, len(in))

	for i := range in {
		o := &in[i]

		access, ok := enumName(w, o.AccessMode, accessModeNames, "accessMode")
		if !ok {
			return nil, false
		}

		squash, ok := enumName(w, o.SquashMode, squashModeNames, "squashMode")
		if !ok {
			return nil, false
		}

		out = append(out, driver.NFSExport{
			IPRanges:   o.IPRanges,
			Network:    o.Network,
			AccessMode: access,
			SquashMode: squash,
			AnonUID:    int64(o.AnonUID),
			AnonGID:    int64(o.AnonGID),
		})
	}

	return out, true
}

func buildNetworks(w http.ResponseWriter, in []networkReq) ([]driver.Network, bool) {
	out := make([]driver.Network, 0, len(in))

	for i := range in {
		n := &in[i]

		modes, ok := normalizeModes(w, n.Modes)
		if !ok {
			return nil, false
		}

		connect, ok := enumName(w, n.ConnectMode, connectModeNames, "connectMode")
		if !ok {
			return nil, false
		}

		out = append(out, driver.Network{
			Network:         n.Network,
			Modes:           modes,
			ReservedIPRange: n.ReservedIPRange,
			ConnectMode:     connect,
		})
	}

	return out, true
}

// normalizeModes resolves the modes[] enum array.
func normalizeModes(w http.ResponseWriter, in []rawEnum) ([]string, bool) {
	out := make([]string, 0, len(in))

	for _, e := range in {
		name, ok, _ := e.normalize(addressModeNames)
		if !ok {
			gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid network mode"))
			return nil, false
		}

		out = append(out, name)
	}

	return out, true
}

// enumName resolves an optional enum. It is empty when the field is absent or
// has the unspecified value, which leaves the default to the provider. An
// unknown token is a 400.
func enumName(w http.ResponseWriter, e rawEnum, names map[int32]string, field string) (string, bool) {
	name, ok, present := e.normalize(names)
	if present && !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid "+field))
		return "", false
	}

	if name == names[0] {
		return "", true
	}

	return name, true
}

// buildPatch turns a masked patch body into an driver.InstancePatch.
func buildPatch(w http.ResponseWriter, mask string, req *instanceRequest) (driver.InstancePatch, bool) {
	patch := driver.InstancePatch{}

	if maskHas(mask, "description") {
		patch.Description, patch.SetDescription = req.Description, true
	}

	if maskHas(mask, "labels") {
		patch.Labels, patch.SetLabels = req.Labels, true
	}

	if maskHas(mask, "fileShares", "file_shares") {
		shares, ok := buildFileShares(w, req.FileShares)
		if !ok {
			return driver.InstancePatch{}, false
		}

		patch.FileShares, patch.SetFileShares = shares, true
	}

	return patch, true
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
