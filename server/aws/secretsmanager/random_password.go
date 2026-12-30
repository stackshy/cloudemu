package secretsmanager

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

func (h *Handler) getRandomPassword(w http.ResponseWriter, r *http.Request) {
	gen, ok := h.secrets.(secretsdriver.PasswordGenerator)
	if !ok {
		writeErr(w, errNotSupported)
		return
	}

	var req getRandomPasswordRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	pw, err := gen.GetRandomPassword(r.Context(), secretsdriver.PasswordConfig{
		Length: req.PasswordLength, ExcludeCharacters: req.ExcludeCharacters, ExcludeNumbers: req.ExcludeNumbers,
		ExcludePunctuation: req.ExcludePunctuation, ExcludeUppercase: req.ExcludeUppercase, ExcludeLowercase: req.ExcludeLowercase,
		IncludeSpace: req.IncludeSpace, RequireEachIncludedType: req.RequireEachIncludedType,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, getRandomPasswordResponse{RandomPassword: pw})
}

type getRandomPasswordRequest struct {
	PasswordLength          int64  `json:"PasswordLength"`
	ExcludeCharacters       string `json:"ExcludeCharacters"`
	ExcludeNumbers          bool   `json:"ExcludeNumbers"`
	ExcludePunctuation      bool   `json:"ExcludePunctuation"`
	ExcludeUppercase        bool   `json:"ExcludeUppercase"`
	ExcludeLowercase        bool   `json:"ExcludeLowercase"`
	IncludeSpace            bool   `json:"IncludeSpace"`
	RequireEachIncludedType bool   `json:"RequireEachIncludedType"`
}

type getRandomPasswordResponse struct {
	RandomPassword string `json:"RandomPassword"`
}
