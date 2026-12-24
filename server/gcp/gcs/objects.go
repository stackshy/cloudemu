package gcs

import (
	"encoding/json"
	"fmt"
	"net/http"

	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// statusClientClosedRequest is what GCS answers to a canceled resumable upload.
const statusClientClosedRequest = 499

// uploadAttrs maps insert-time object metadata to driver attributes.
func uploadAttrs(meta *uploadMetadata) *storagedriver.GCSObjectAttrs {
	attrs := &storagedriver.GCSObjectAttrs{
		CacheControl:       meta.CacheControl,
		ContentEncoding:    meta.ContentEncoding,
		ContentDisposition: meta.ContentDisposition,
		ContentLanguage:    meta.ContentLanguage,
		StorageClass:       meta.StorageClass,
		ExpectedMD5:        meta.MD5Hash,
		ExpectedCRC32C:     meta.CRC32C,
		TemporaryHold:      meta.TemporaryHold,
		EventBasedHold:     meta.EventBasedHold,
	}

	if r := meta.Retention; r != nil {
		attrs.Retention = &storagedriver.GCSObjectRetention{Mode: r.Mode, RetainUntilTime: r.RetainUntilTime}
	}

	return attrs
}

// cancelResumable drops a resumable session (DELETE on the session URI).
func (h *Handler) cancelResumable(w http.ResponseWriter, sessionID string) {
	h.resumableMu.Lock()
	_, ok := h.resumable[sessionID]
	delete(h.resumable, sessionID)
	h.resumableMu.Unlock()

	if !ok {
		writeError(w, http.StatusNotFound, "notFound", "resumable upload session not found")
		return
	}

	w.WriteHeader(statusClientClosedRequest)
}

// withRetentionPatch decodes the retention field of an object patch: null or an
// empty object removes the configuration.
func withRetentionPatch(upd *storagedriver.GCSObjectUpdate, raw json.RawMessage, override bool) error {
	upd.OverrideUnlockedRetention = override

	if len(raw) == 0 {
		return nil
	}

	var cfg *retentionConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("invalid retention: %w", err)
	}

	if cfg == nil || (cfg.Mode == "" && cfg.RetainUntilTime == "") {
		upd.RemoveRetention = true
		return nil
	}

	upd.Retention = &storagedriver.GCSObjectRetention{Mode: cfg.Mode, RetainUntilTime: cfg.RetainUntilTime}

	return nil
}
