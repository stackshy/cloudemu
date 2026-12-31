package vertexai

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/vertexai/driver"
)

// wireContent is the JSON shape of a generateContent content turn.
type wireContent struct {
	Role  string `json:"role"`
	Parts []struct {
		Text string `json:"text"`
	} `json:"parts"`
}

type wireGenerateRequest struct {
	Contents          []wireContent `json:"contents"`
	SystemInstruction *wireContent  `json:"systemInstruction"`
	GenerationConfig  *struct {
		Temperature     *float64 `json:"temperature"`
		TopP            *float64 `json:"topP"`
		TopK            *int     `json:"topK"`
		MaxOutputTokens *int     `json:"maxOutputTokens"`
	} `json:"generationConfig"`
}

func toContents(in []wireContent) []driver.Content {
	out := make([]driver.Content, 0, len(in))

	for _, c := range in {
		parts := make([]driver.Part, 0, len(c.Parts))
		for _, p := range c.Parts {
			parts = append(parts, driver.Part{Text: p.Text})
		}

		out = append(out, driver.Content{Role: c.Role, Parts: parts})
	}

	return out
}

func toDriverRequest(req wireGenerateRequest) driver.GenerateContentRequest {
	dr := driver.GenerateContentRequest{Contents: toContents(req.Contents)}

	if req.SystemInstruction != nil {
		si := toContents([]wireContent{*req.SystemInstruction})
		dr.SystemInstruction = &si[0]
	}

	if req.GenerationConfig != nil {
		dr.GenerationConfig = &driver.GenerationConfig{
			Temperature:     req.GenerationConfig.Temperature,
			TopP:            req.GenerationConfig.TopP,
			TopK:            req.GenerationConfig.TopK,
			MaxOutputTokens: req.GenerationConfig.MaxOutputTokens,
		}
	}

	return dr
}

func generateResponseJSON(resp *driver.GenerateContentResponse) map[string]any {
	cands := make([]map[string]any, 0, len(resp.Candidates))

	for _, c := range resp.Candidates {
		parts := make([]map[string]any, 0, len(c.Content.Parts))
		for _, p := range c.Content.Parts {
			parts = append(parts, map[string]any{"text": p.Text})
		}

		cands = append(cands, map[string]any{
			"content":      map[string]any{"role": c.Content.Role, "parts": parts},
			"finishReason": c.FinishReason,
		})
	}

	return map[string]any{
		"candidates": cands,
		"usageMetadata": map[string]any{
			"promptTokenCount":     resp.UsageMetadata.PromptTokenCount,
			"candidatesTokenCount": resp.UsageMetadata.CandidatesTokenCount,
			"totalTokenCount":      resp.UsageMetadata.TotalTokenCount,
		},
	}
}

// servePublishers handles /v1/publishers/{pub}/models/{model}:{action}.
func (h *Handler) servePublishers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)

		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/v1/")

	model, action := splitActionPair(rest)
	if action == "" {
		writeCErr(w, cerrors.New(cerrors.NotFound, "missing action on publishers path"))

		return
	}

	h.runGenAI(w, r, model, action)
}

// projectPublisherModel parses the project-scoped publisher model path,
// /{v1|v1beta1}/projects/{p}/locations/{l}/publishers/{pub}/models/{m}:{action},
// into the "publishers/{pub}/models/{m}" model name and the action.
func projectPublisherModel(urlPath string) (model, action string, ok bool) {
	rest, found := strings.CutPrefix(urlPath, pathPrefix)
	if !found {
		if rest, found = strings.CutPrefix(urlPath, v1beta1Prefix); !found {
			return "", "", false
		}
	}

	parts := strings.SplitN(rest, "/", 4) //nolint:mnd // {p}/locations/{l}/{publishers/...}
	if len(parts) < 4 || parts[1] != locationsSeg || !strings.HasPrefix(parts[3], publishersColl+"/") {
		return "", "", false
	}

	model, action = splitActionPair(parts[3])

	return model, action, true
}

// servePublisherModel handles the project-scoped publisher model path the
// Vertex SDKs call.
func (h *Handler) servePublisherModel(w http.ResponseWriter, r *http.Request, model, action string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)

		return
	}

	if action == "" {
		writeCErr(w, cerrors.New(cerrors.NotFound, "missing action on publishers path"))

		return
	}

	h.runGenAI(w, r, model, action)
}

// runGenAI dispatches generateContent / countTokens for either a publisher
// model path or an endpoint resource name.
func (h *Handler) runGenAI(w http.ResponseWriter, r *http.Request, model, action string) {
	var req wireGenerateRequest
	if !decode(w, r, &req) {
		return
	}

	switch action {
	case actionGenerateContent:
		resp, err := h.svc.GenerateContent(r.Context(), model, toDriverRequest(req))
		if err != nil {
			writeCErr(w, err)

			return
		}

		writeJSON(w, generateResponseJSON(resp))
	case actionStreamGenerateContent:
		resp, err := h.svc.GenerateContent(r.Context(), model, toDriverRequest(req))
		if err != nil {
			writeCErr(w, err)

			return
		}

		// streamGenerateContent returns a JSON array of response chunks; emit a
		// single-element array so SDK stream decoders iterate it correctly
		// (a lone object fails array-decoding / yields zero chunks).
		writeJSON(w, []map[string]any{generateResponseJSON(resp)})
	case actionCountTokens:
		resp, err := h.svc.CountTokens(r.Context(), model, toDriverRequest(req))
		if err != nil {
			writeCErr(w, err)

			return
		}

		writeJSON(w, map[string]any{"totalTokens": resp.TotalTokens})
	default:
		writeCErr(w, cerrors.New(cerrors.NotFound, "unknown generative action: "+action))
	}
}
