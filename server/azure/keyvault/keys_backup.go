package keyvault

import (
	"encoding/base64"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

// backupKey handles POST /keys/{name}/backup.
func (h *KeysHandler) backupKey(w http.ResponseWriter, r *http.Request, name string) {
	blob, err := h.kv.BackupKey(r.Context(), vaultFromRequest(r), name)
	if err != nil {
		writeKeyErr(w, err)
		return
	}

	writeJSON(w, backupResultJSON{Value: base64.RawURLEncoding.EncodeToString(blob)})
}

// restoreKey handles POST /keys/restore.
func (h *KeysHandler) restoreKey(w http.ResponseWriter, r *http.Request) {
	var req restoreRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	blob, err := base64.RawURLEncoding.DecodeString(req.Value)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BadParameter", "invalid key backup blob")
		return
	}

	key, err := h.kv.RestoreKey(r.Context(), vaultFromRequest(r), blob)
	if err != nil {
		writeKeyErr(w, err)
		return
	}

	writeJSON(w, toKeyBundle(r, key))
}
