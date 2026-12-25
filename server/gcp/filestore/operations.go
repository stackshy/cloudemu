package filestore

import (
	"encoding/json"
	"net/http"
	"strings"

	fsprov "github.com/stackshy/cloudemu/v2/providers/gcp/filestore"
	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// createInstance handles POST .../instances?instanceId={i}: Create (LRO).
func (h *Handler) createInstance(w http.ResponseWriter, r *http.Request, rt route) {
	instanceID := r.URL.Query().Get("instanceId")
	if instanceID == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "instanceId query parameter is required")
		return
	}

	var body instanceRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	m, ok := buildModel(w, &body)
	if !ok {
		return
	}

	created, err := h.fs.Create(instanceName(rt.project, rt.location, instanceID), m)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.writeDoneOperation(w, rt, "create", created)
}

// getInstance handles GET .../instances/{i}: Get.
func (h *Handler) getInstance(w http.ResponseWriter, rt route) {
	m, err := h.fs.Get(instanceName(rt.project, rt.location, rt.name))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toJSON(m))
}

// listInstances handles GET .../instances: List, scoped to (project, location).
func (h *Handler) listInstances(w http.ResponseWriter, rt route) {
	models := h.fs.List(rt.project, rt.location)

	out := make([]instanceJSON, 0, len(models))
	for _, m := range models {
		out = append(out, toJSON(m))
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

	m, err := h.fs.Patch(instanceName(rt.project, rt.location, rt.name), &patch)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.writeDoneOperation(w, rt, "update", m)
}

// deleteInstance handles DELETE .../instances/{i}: Delete (LRO).
func (h *Handler) deleteInstance(w http.ResponseWriter, rt route) {
	name := instanceName(rt.project, rt.location, rt.name)
	if err := h.fs.Delete(name); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.writeOperation(w, rt, "delete", name, opmeta.Empty())
}

// Filestore Any type URLs a done operation carries.
const (
	instanceTypeURL = "type.googleapis.com/google.cloud.filestore.v1.Instance"
	opMetaTypeURL   = "type.googleapis.com/google.cloud.common.OperationMetadata"
)

// writeDoneOperation registers and returns a completed operation carrying the
// instance as a typed Any response (Create / Update).
func (h *Handler) writeDoneOperation(w http.ResponseWriter, rt route, verb string, m *fsprov.Instance) {
	resp := opmeta.Response(toJSON(m), instanceTypeURL)
	if resp == nil {
		gcprest.WriteError(w, http.StatusInternalServerError, "internalError", "cannot render instance")
		return
	}

	h.writeOperation(w, rt, verb, m.Name, resp)
}

// writeOperation registers and writes a completed operation with the given
// response and an OperationMetadata Any. Each call mints a fresh operation id.
func (h *Handler) writeOperation(w http.ResponseWriter, rt route, verb, target string, resp json.RawMessage) {
	now := h.fs.Now()
	name := operationName(rt.project, rt.location, opmeta.NewID(now))
	meta := opmeta.Metadata(opMetaTypeURL, now, target, verb)

	h.ops.RegisterWithMetadata(name, resp, meta)

	gcprest.WriteJSON(w, http.StatusOK, operationJSON{Name: name, Done: true, Metadata: meta, Response: resp})
}

// buildModel validates and normalizes a create body into a stored model. On any
// validation failure it writes the error and returns ok=false.
func buildModel(w http.ResponseWriter, req *instanceRequest) (*fsprov.Instance, bool) {
	tier, tierOK, present := req.Tier.normalize(tierNames)
	if !present || !tierOK || tier == "TIER_UNSPECIFIED" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "tier is required and must be a valid Tier")
		return nil, false
	}

	shares, ok := buildFileShares(w, req.FileShares)
	if !ok {
		return nil, false
	}

	networks, ok := buildNetworks(w, req.Networks)
	if !ok {
		return nil, false
	}

	return &fsprov.Instance{
		Description: req.Description,
		Tier:        tier,
		Labels:      req.Labels,
		FileShares:  shares,
		Networks:    networks,
		Etag:        req.Etag,
		KMSKeyName:  req.KmsKeyName,
	}, true
}

func buildFileShares(w http.ResponseWriter, in []fileShareReq) ([]fsprov.FileShare, bool) {
	out := make([]fsprov.FileShare, 0, len(in))

	for i := range in {
		fs := &in[i]

		opts, ok := buildNfsOptions(w, fs.NfsExportOptions)
		if !ok {
			return nil, false
		}

		out = append(out, fsprov.FileShare{
			Name:             fs.Name,
			CapacityGb:       int64(fs.CapacityGb),
			SourceBackup:     fs.SourceBackup,
			NFSExportOptions: opts,
		})
	}

	return out, true
}

func buildNfsOptions(w http.ResponseWriter, in []nfsExportReq) ([]fsprov.NFSExport, bool) {
	out := make([]fsprov.NFSExport, 0, len(in))

	for i := range in {
		o := &in[i]

		access, ok := normalizeOr(w, o.AccessMode, accessModeNames, fsprov.DefaultAccessMode, "accessMode")
		if !ok {
			return nil, false
		}

		squash, ok := normalizeOr(w, o.SquashMode, squashModeNames, fsprov.DefaultSquashMode, "squashMode")
		if !ok {
			return nil, false
		}

		out = append(out, fsprov.NFSExport{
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

func buildNetworks(w http.ResponseWriter, in []networkReq) ([]fsprov.Network, bool) {
	out := make([]fsprov.Network, 0, len(in))

	for i := range in {
		n := &in[i]

		modes, ok := normalizeModes(w, n.Modes)
		if !ok {
			return nil, false
		}

		connect, ok := normalizeOr(w, n.ConnectMode, connectModeNames, fsprov.DefaultConnectMode, "connectMode")
		if !ok {
			return nil, false
		}

		out = append(out, fsprov.Network{
			Network:         n.Network,
			Modes:           modes,
			ReservedIPRange: n.ReservedIPRange,
			ConnectMode:     connect,
		})
	}

	return out, true
}

// normalizeModes resolves the modes[] enum array, defaulting to MODE_IPV4 when
// omitted (as real Filestore requires an IPv4 mode).
func normalizeModes(w http.ResponseWriter, in []rawEnum) ([]string, bool) {
	if len(in) == 0 {
		return []string{fsprov.DefaultAddressMode}, true
	}

	out := make([]string, 0, len(in))

	for _, e := range in {
		name, ok, _ := e.normalize(addressModeNames)
		if !ok {
			gcprest.WriteError(w, http.StatusBadRequest, "invalid", "invalid network mode")
			return nil, false
		}

		out = append(out, name)
	}

	return out, true
}

// normalizeOr resolves an optional enum, substituting def when the field is
// absent or the unspecified value. A present-but-invalid token is a 400.
func normalizeOr(w http.ResponseWriter, e rawEnum, names map[int32]string, def, field string) (string, bool) {
	name, ok, present := e.normalize(names)
	if present && !ok {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "invalid "+field)
		return "", false
	}

	if !present || strings.HasSuffix(name, "_UNSPECIFIED") {
		return def, true
	}

	return name, true
}

// buildPatch turns a masked patch body into an fsprov.InstancePatch.
func buildPatch(w http.ResponseWriter, mask string, req *instanceRequest) (fsprov.InstancePatch, bool) {
	patch := fsprov.InstancePatch{}

	if maskHas(mask, "description") {
		patch.Description, patch.SetDescription = req.Description, true
	}

	if maskHas(mask, "labels") {
		patch.Labels, patch.SetLabels = req.Labels, true
	}

	if maskHas(mask, "fileShares", "file_shares") {
		shares, ok := buildFileShares(w, req.FileShares)
		if !ok {
			return fsprov.InstancePatch{}, false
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

// --- model -> wire ---

func toJSON(m *fsprov.Instance) instanceJSON {
	out := instanceJSON{
		Name:        m.Name,
		Description: m.Description,
		State:       m.State,
		CreateTime:  rfc3339(m.CreateTime),
		Tier:        m.Tier,
		Labels:      m.Labels,
		Etag:        m.Etag,
		KmsKeyName:  m.KMSKeyName,
	}

	for i := range m.FileShares {
		out.FileShares = append(out.FileShares, fileShareToJSON(&m.FileShares[i]))
	}

	for i := range m.Networks {
		out.Networks = append(out.Networks, networkToJSON(&m.Networks[i]))
	}

	return out
}

func fileShareToJSON(fs *fsprov.FileShare) fileShareJSON {
	out := fileShareJSON{
		Name:         fs.Name,
		CapacityGb:   jsonInt64(fs.CapacityGb),
		SourceBackup: fs.SourceBackup,
	}

	for i := range fs.NFSExportOptions {
		o := &fs.NFSExportOptions[i]
		out.NfsExportOptions = append(out.NfsExportOptions, nfsExportJSON{
			IPRanges:   o.IPRanges,
			Network:    o.Network,
			AccessMode: o.AccessMode,
			SquashMode: o.SquashMode,
			AnonUID:    jsonInt64(o.AnonUID),
			AnonGID:    jsonInt64(o.AnonGID),
		})
	}

	return out
}

func networkToJSON(n *fsprov.Network) networkJSON {
	return networkJSON{
		Network:         n.Network,
		Modes:           n.Modes,
		ReservedIPRange: n.ReservedIPRange,
		IPAddresses:     n.IPAddresses,
		ConnectMode:     n.ConnectMode,
	}
}
