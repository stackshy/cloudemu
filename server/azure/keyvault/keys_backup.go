package keyvault

import (
	"encoding/base64"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
	blob, ok := decodeRestoreBlob(w, r, "key")
	if !ok {
		return
	}

	key, err := h.kv.RestoreKey(r.Context(), vaultFromRequest(r), blob)
	if err != nil {
		writeKeyErr(w, err)
		return
	}

	writeJSON(w, toKeyBundle(r, key))
}

// decodeRestoreBlob reads a restore request body and decodes its base64url
// backup blob, writing a 400 when either step fails. kind names the object in
// the error ("key", "secret").
func decodeRestoreBlob(w http.ResponseWriter, r *http.Request, kind string) ([]byte, bool) {
	var req restoreRequest
	if !wire.DecodeJSON(w, r, &req) {
		return nil, false
	}

	blob, err := base64.RawURLEncoding.DecodeString(req.Value)
	if err != nil {
		writeCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid "+kind+" backup blob"))

		return nil, false
	}

	return blob, true
}
