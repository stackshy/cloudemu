package ai

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	csdriver "github.com/stackshy/cloudemu/v2/services/azureai/driver"
)

const (
	subRaiBlocklistItems   = "raiBlocklistItems"
	actionAddBlocklistItem = "addRaiBlocklistItems"
	actionDelBlocklistItem = "deleteRaiBlocklistItems"
	blocklistValueKey      = "value"
	fieldID                = "id"
	fieldName              = "name"
	fieldType              = "type"
	fieldProperties        = "properties"
	fieldDescription       = "description"
)

func raiBlocklistJSON(b *csdriver.RaiBlocklist) map[string]any {
	out := map[string]any{
		fieldID:         b.ID,
		fieldName:       b.Name,
		fieldType:       csProvider + "/accounts/" + collRaiBlocklists,
		fieldProperties: map[string]any{fieldDescription: b.Description},
	}
	if b.Tags != nil {
		out["tags"] = b.Tags
	}

	return out
}

func raiBlocklistItemJSON(it *csdriver.RaiBlocklistItem) map[string]any {
	out := map[string]any{
		fieldID:   it.ID,
		fieldName: it.Name,
		fieldType: csProvider + "/accounts/" + collRaiBlocklists + "/" + subRaiBlocklistItems,
		fieldProperties: map[string]any{
			"pattern": it.Pattern,
			"isRegex": it.IsRegex,
		},
	}
	if it.Tags != nil {
		out["tags"] = it.Tags
	}

	return out
}

func (h *CognitiveServicesHandler) serveRaiBlocklists(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.IsExtension() {
		azurearm.RejectChild(w, r, rp)

		return
	}

	switch {
	case rp.SubResourceName == "":
		h.listRaiBlocklists(w, r, rp)
	case rp.SubResourceAction == "":
		h.serveRaiBlocklist(w, r, rp)
	case rp.SubResourceAction == actionAddBlocklistItem && rp.Rest == "":
		h.batchAddBlocklistItems(w, r, rp)
	case rp.SubResourceAction == actionDelBlocklistItem && rp.Rest == "":
		h.batchDeleteBlocklistItems(w, r, rp)
	case rp.SubResourceAction == subRaiBlocklistItems && !strings.Contains(rp.Rest, "/"):
		h.serveRaiBlocklistItems(w, r, rp)
	default:
		azurearm.RejectChild(w, r, rp)
	}
}

func (h *CognitiveServicesHandler) listRaiBlocklists(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)

		return
	}

	bls, err := h.svc.ListRaiBlocklists(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(bls))
	for i := range bls {
		out = append(out, raiBlocklistJSON(&bls[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{blocklistValueKey: out})
}

func (h *CognitiveServicesHandler) serveRaiBlocklist(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	rg, account, name := rp.ResourceGroup, rp.ResourceName, rp.SubResourceName

	switch r.Method {
	case http.MethodPut:
		var body struct {
			Tags       map[string]string `json:"tags"`
			Properties struct {
				Description string `json:"description"`
			} `json:"properties"`
		}

		if !azurearm.DecodeJSON(w, r, &body) {
			return
		}

		b, err := h.svc.CreateRaiBlocklist(r.Context(), csdriver.RaiBlocklistConfig{
			Account: account, ResourceGroup: rg, Name: name,
			Description: body.Properties.Description, Tags: body.Tags,
		})
		writeChild(w, raiBlocklistJSON, b, err)
	case http.MethodGet:
		b, err := h.svc.GetRaiBlocklist(r.Context(), rg, account, name)
		writeChild(w, raiBlocklistJSON, b, err)
	case http.MethodDelete:
		if err := h.svc.DeleteRaiBlocklist(r.Context(), rg, account, name); err != nil {
			azurearm.WriteCErr(w, err)

			return
		}

		w.WriteHeader(http.StatusNoContent)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *CognitiveServicesHandler) serveRaiBlocklistItems(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.Rest == "" {
		h.listRaiBlocklistItems(w, r, rp)

		return
	}

	rg, account, bl, item := rp.ResourceGroup, rp.ResourceName, rp.SubResourceName, rp.Rest

	switch r.Method {
	case http.MethodPut:
		var body struct {
			Tags       map[string]string `json:"tags"`
			Properties struct {
				Pattern string `json:"pattern"`
				IsRegex bool   `json:"isRegex"`
			} `json:"properties"`
		}

		if !azurearm.DecodeJSON(w, r, &body) {
			return
		}

		it, err := h.svc.CreateRaiBlocklistItem(r.Context(), csdriver.RaiBlocklistItemConfig{
			Account: account, ResourceGroup: rg, Blocklist: bl, Name: item,
			Pattern: body.Properties.Pattern, IsRegex: body.Properties.IsRegex, Tags: body.Tags,
		})
		writeChild(w, raiBlocklistItemJSON, it, err)
	case http.MethodGet:
		it, err := h.svc.GetRaiBlocklistItem(r.Context(), rg, account, bl, item)
		writeChild(w, raiBlocklistItemJSON, it, err)
	case http.MethodDelete:
		if err := h.svc.DeleteRaiBlocklistItem(r.Context(), rg, account, bl, item); err != nil {
			azurearm.WriteCErr(w, err)

			return
		}

		w.WriteHeader(http.StatusNoContent)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *CognitiveServicesHandler) listRaiBlocklistItems(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)

		return
	}

	items, err := h.svc.ListRaiBlocklistItems(r.Context(), rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(items))
	for i := range items {
		out = append(out, raiBlocklistItemJSON(&items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{blocklistValueKey: out})
}

func (h *CognitiveServicesHandler) batchAddBlocklistItems(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)

		return
	}

	var body []struct {
		Name       string `json:"name"`
		Properties struct {
			Pattern string `json:"pattern"`
			IsRegex bool   `json:"isRegex"`
		} `json:"properties"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	cfgs := make([]csdriver.RaiBlocklistItemConfig, 0, len(body))
	for _, it := range body {
		cfgs = append(cfgs, csdriver.RaiBlocklistItemConfig{
			Name:    it.Name,
			Pattern: it.Properties.Pattern,
			IsRegex: it.Properties.IsRegex,
		})
	}

	bl, err := h.svc.BatchAddRaiBlocklistItems(r.Context(), rp.ResourceGroup, rp.ResourceName, rp.SubResourceName, cfgs)
	writeChild(w, raiBlocklistJSON, bl, err)
}

func (h *CognitiveServicesHandler) batchDeleteBlocklistItems(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)

		return
	}

	var names []string
	if !azurearm.DecodeJSON(w, r, &names) {
		return
	}

	if err := h.svc.BatchDeleteRaiBlocklistItems(
		r.Context(), rp.ResourceGroup, rp.ResourceName, rp.SubResourceName, names,
	); err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}
