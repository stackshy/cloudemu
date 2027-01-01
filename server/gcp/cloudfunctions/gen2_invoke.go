package cloudfunctions

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// serveV2Call answers the gen2 invoke path, POST .../functions/{name}:call. gen2
// has no v1-style :call in the public API (it is invoked over the Cloud Run uri
// or Eventarc), but the emulator exposes one so users can exercise the invoke
// control flow uniformly; it returns the same {executionId, result|error} model
// as the gen1 :call, running the echo stub by default or the real engine when
// one is configured.
func (h *Handler) serveV2Call(w http.ResponseWriter, r *http.Request, p v2Path) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	if h.findV2(w, r, p) == nil {
		return
	}

	var req callRequest
	if !decodeJSON(w, r, &req, msgCall) {
		return
	}

	out, err := h.fn.Invoke(r.Context(), sdrv.InvokeInput{
		FunctionName: p.fullName(),
		Payload:      []byte(req.Data),
		InvokeType:   "RequestResponse",
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := callResponse{ExecutionID: idgen.FunctionExecutionID()}

	if out.Error != "" {
		resp.Error = out.Error
	} else {
		resp.Result = string(out.Payload)
	}

	writeJSON(w, http.StatusOK, resp)
}
