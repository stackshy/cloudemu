package kms

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
)

const trueValue = "true"

// writeKMSErr writes a backend error as Cloud KMS does.
func writeKMSErr(w http.ResponseWriter, err error) {
	gcprest.WriteCErr(w, err)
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

// --- key rings ---

func (h *Handler) createKeyRing(w http.ResponseWriter, r *http.Request, rt *route) {
	rt.keyRing = r.URL.Query().Get("keyRingId")

	kr, err := h.kms.CreateKeyRing(r.Context(), rt.ref())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toKeyRingJSON(&kr))
}

func (h *Handler) getKeyRing(w http.ResponseWriter, r *http.Request, rt *route) {
	kr, err := h.kms.GetKeyRing(r.Context(), rt.ref())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toKeyRingJSON(&kr))
}

func (h *Handler) listKeyRings(w http.ResponseWriter, r *http.Request, rt *route) {
	rings, err := h.kms.ListKeyRings(r.Context(), rt.ref())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	out := make([]keyRingJSON, 0, len(rings))
	for i := range rings {
		out = append(out, toKeyRingJSON(&rings[i]))
	}

	gcprest.WriteJSON(w, http.StatusOK, listKeyRingsResponse{KeyRings: out, TotalSize: len(out)})
}

// --- crypto keys ---

func (h *Handler) createCryptoKey(w http.ResponseWriter, r *http.Request, rt *route) {
	var req createCryptoKeyRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	cfg := buildCryptoKeyConfig(r.URL.Query().Get("cryptoKeyId"), &req)
	cfg.SkipInitialVersion = r.URL.Query().Get("skipInitialVersionCreation") == trueValue

	ck, err := h.kms.CreateCryptoKey(r.Context(), rt.ref(), &cfg)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toCryptoKeyJSON(&ck))
}

func buildCryptoKeyConfig(id string, req *createCryptoKeyRequest) kmsdriver.GCPKeyConfig {
	cfg := kmsdriver.GCPKeyConfig{
		ID:                       id,
		Purpose:                  req.Purpose.name(kmsdriver.GCPPurposes),
		RotationPeriod:           req.RotationPeriod,
		NextRotationTime:         req.NextRotationTime,
		Labels:                   req.Labels,
		ImportOnly:               req.ImportOnly,
		DestroyScheduledDuration: req.DestroyScheduledDuration,
		CryptoKeyBackend:         req.CryptoKeyBackend,
	}

	if vt := req.VersionTemplate; vt != nil {
		cfg.Algorithm = vt.Algorithm.name(kmsdriver.GCPAlgorithms)
		cfg.ProtectionLevel = vt.ProtectionLevel.name(kmsdriver.GCPProtectionLevels)
	}

	return cfg
}

func (h *Handler) getCryptoKey(w http.ResponseWriter, r *http.Request, rt *route) {
	ck, err := h.kms.GetCryptoKey(r.Context(), rt.ref())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toCryptoKeyJSON(&ck))
}

func (h *Handler) listCryptoKeys(w http.ResponseWriter, r *http.Request, rt *route) {
	keys, err := h.kms.ListCryptoKeys(r.Context(), rt.ref())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	out := make([]cryptoKeyJSON, 0, len(keys))
	for i := range keys {
		out = append(out, toCryptoKeyJSON(&keys[i]))
	}

	gcprest.WriteJSON(w, http.StatusOK, listCryptoKeysResponse{CryptoKeys: out, TotalSize: len(out)})
}

func (h *Handler) patchCryptoKey(w http.ResponseWriter, r *http.Request, rt *route) {
	var req createCryptoKeyRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	patch := buildCryptoKeyPatch(r.URL.Query().Get("updateMask"), &req)

	ck, err := h.kms.UpdateCryptoKey(r.Context(), rt.ref(), &patch)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toCryptoKeyJSON(&ck))
}

// buildCryptoKeyPatch turns a masked patch body into a KeyPatch.
func buildCryptoKeyPatch(mask string, req *createCryptoKeyRequest) kmsdriver.GCPKeyPatch {
	patch := kmsdriver.GCPKeyPatch{}

	if maskHas(mask, "labels") {
		patch.Labels = &req.Labels
	}

	if maskHas(mask, "rotationPeriod", "rotation_period") {
		patch.RotationPeriod = &req.RotationPeriod
	}

	if maskHas(mask, "nextRotationTime", "next_rotation_time") {
		patch.NextRotationTime = &req.NextRotationTime
	}

	if req.VersionTemplate != nil {
		applyVersionTemplatePatch(mask, req.VersionTemplate, &patch)
	}

	return patch
}

func applyVersionTemplatePatch(mask string, vt *versionTemplateJSON, patch *kmsdriver.GCPKeyPatch) {
	if vt.Algorithm.set && maskHas(mask, "versionTemplate", "versionTemplate.algorithm", "version_template.algorithm") {
		algo := vt.Algorithm.name(kmsdriver.GCPAlgorithms)
		patch.Algorithm = &algo
	}

	if vt.ProtectionLevel.set && maskHas(mask, "versionTemplate", "versionTemplate.protectionLevel", "version_template.protection_level") {
		prot := vt.ProtectionLevel.name(kmsdriver.GCPProtectionLevels)
		patch.ProtectionLevel = &prot
	}
}

func (h *Handler) updatePrimaryVersion(w http.ResponseWriter, r *http.Request, rt *route) {
	var req updatePrimaryVersionRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	ck, err := h.kms.UpdateCryptoKeyPrimaryVersion(r.Context(), rt.ref(), req.CryptoKeyVersionID)
	if err != nil {
		writeKMSErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toCryptoKeyJSON(&ck))
}

// --- versions ---

func (h *Handler) createVersion(w http.ResponseWriter, r *http.Request, rt *route) {
	var req createVersionRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	v, err := h.kms.CreateCryptoKeyVersion(r.Context(), rt.ref(), req.State.name(kmsdriver.GCPVersionStates))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toVersionJSON(&v))
}

func (h *Handler) getVersion(w http.ResponseWriter, r *http.Request, rt *route) {
	v, err := h.kms.GetCryptoKeyVersion(r.Context(), rt.ref())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toVersionJSON(&v))
}

func (h *Handler) listVersions(w http.ResponseWriter, r *http.Request, rt *route) {
	versions, err := h.kms.ListCryptoKeyVersions(r.Context(), rt.ref())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	out := make([]versionJSON, 0, len(versions))
	for i := range versions {
		out = append(out, toVersionJSON(&versions[i]))
	}

	gcprest.WriteJSON(w, http.StatusOK, listVersionsResponse{CryptoKeyVersions: out, TotalSize: len(out)})
}

func (h *Handler) patchVersion(w http.ResponseWriter, r *http.Request, rt *route) {
	var req patchVersionRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	state := ""

	if maskHas(r.URL.Query().Get("updateMask"), "state") {
		state = req.State.name(kmsdriver.GCPVersionStates)
	}

	v, err := h.kms.UpdateCryptoKeyVersion(r.Context(), rt.ref(), state)
	if err != nil {
		writeKMSErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toVersionJSON(&v))
}

func (h *Handler) destroyVersion(w http.ResponseWriter, r *http.Request, rt *route) {
	v, err := h.kms.DestroyCryptoKeyVersion(r.Context(), rt.ref())
	if err != nil {
		writeKMSErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toVersionJSON(&v))
}

func (h *Handler) restoreVersion(w http.ResponseWriter, r *http.Request, rt *route) {
	v, err := h.kms.RestoreCryptoKeyVersion(r.Context(), rt.ref())
	if err != nil {
		writeKMSErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toVersionJSON(&v))
}
