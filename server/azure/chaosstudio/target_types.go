package chaosstudio

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/chaosstudio/driver"
)

const typeLocations = "locations"

// isTargetTypesPath reports whether rp is
// /subscriptions/{s}/providers/Microsoft.Chaos/locations/{l}/targetTypes[/{t}].
func isTargetTypesPath(rp *azurearm.ResourcePath) bool {
	return rp.ResourceGroup == "" && strings.EqualFold(rp.ResourceType, typeLocations) &&
		strings.EqualFold(rp.SubResource, "targetTypes") && rp.SubResourceAction == ""
}

type targetTypeJSON struct {
	ID         string               `json:"id"`
	Name       string               `json:"name"`
	Type       string               `json:"type"`
	Location   string               `json:"location"`
	Properties targetTypeProperties `json:"properties"`
}

type targetTypeProperties struct {
	DisplayName   string   `json:"displayName"`
	ResourceTypes []string `json:"resourceTypes"`
}

type targetTypeList struct {
	Value []targetTypeJSON `json:"value"`
}

func (h *Handler) serveTargetTypes(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	if rp.SubResourceName != "" {
		t, err := h.store.GetTargetType(r.Context(), rp.ResourceName, rp.SubResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toTargetType(t, rp))

		return
	}

	items, err := h.store.ListTargetTypes(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := targetTypeList{Value: make([]targetTypeJSON, 0, len(items))}
	for i := range items {
		out.Value = append(out.Value, toTargetType(&items[i], rp))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func toTargetType(t *driver.TargetType, rp *azurearm.ResourcePath) targetTypeJSON {
	return targetTypeJSON{
		ID: "/subscriptions/" + rp.Subscription + "/providers/" + providerName + "/" + typeLocations + "/" +
			rp.ResourceName + "/targetTypes/" + t.Name,
		Name: t.Name, Type: providerName + "/" + typeLocations + "/targetTypes", Location: rp.ResourceName,
		Properties: targetTypeProperties{DisplayName: t.DisplayName, ResourceTypes: t.ResourceTypes},
	}
}
