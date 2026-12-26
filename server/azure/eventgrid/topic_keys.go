package eventgrid

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// regenerateKeyRequest is the RegenerateKey request body of a topic or domain.
type regenerateKeyRequest struct {
	KeyName string `json:"keyName"`
}

// writeKeys answers with the two keys, or with the error of the call that
// returned them.
func writeKeys(w http.ResponseWriter, keys *ebdriver.EventGridKeys, err error) {
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, topicSharedAccessKeys{Key1: keys.Key1, Key2: keys.Key2})
}

// listTopicKeys serves Topics.ListSharedAccessKeys.
func (h *Handler) listTopicKeys(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	keys, err := h.grid.TopicKeys(r.Context(), rp.ResourceName)
	writeKeys(w, keys, err)
}

// regenerateTopicKey serves Topics.RegenerateKey.
func (h *Handler) regenerateTopicKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body regenerateKeyRequest
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	keys, err := h.grid.RegenerateTopicKey(r.Context(), rp.ResourceName, body.KeyName)
	writeKeys(w, keys, err)
}
