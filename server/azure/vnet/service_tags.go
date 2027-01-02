package vnet

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	typeLocations = "locations"
	// serviceTagsChange is the change number of the sample, which never changes.
	serviceTagsChange = "1"
	serviceTagsCloud  = "Public"
)

// isServiceTagsPath reports whether rp is
// /subscriptions/{s}/providers/Microsoft.Network/locations/{l}/serviceTags.
func isServiceTagsPath(rp *azurearm.ResourcePath) bool {
	return rp.ResourceGroup == "" && strings.EqualFold(rp.SubResource, "serviceTags") && rp.SubResourceName == ""
}

type serviceTagList struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Type         string           `json:"type"`
	ChangeNumber string           `json:"changeNumber"`
	Cloud        string           `json:"cloud"`
	Values       []serviceTagJSON `json:"values"`
}

type serviceTagJSON struct {
	Name       string               `json:"name"`
	ID         string               `json:"id"`
	Properties serviceTagProperties `json:"properties"`
}

type serviceTagProperties struct {
	ChangeNumber    string   `json:"changeNumber"`
	Region          string   `json:"region"`
	SystemService   string   `json:"systemService"`
	AddressPrefixes []string `json:"addressPrefixes"`
}

func (h *Handler) serveServiceTags(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	tags, ok := h.net.(netdriver.AzureServiceTags)
	if !ok || r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "service tags are not supported: "+r.Method))
		return
	}

	items, err := tags.ListServiceTags(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := serviceTagList{
		ID:   "/subscriptions/" + rp.Subscription + "/providers/" + providerName + "/serviceTags/" + serviceTagsCloud,
		Name: serviceTagsCloud, Type: providerName + "/serviceTags", ChangeNumber: serviceTagsChange,
		Cloud: serviceTagsCloud, Values: make([]serviceTagJSON, 0, len(items)),
	}

	for i := range items {
		out.Values = append(out.Values, serviceTagJSON{
			Name: items[i].Name, ID: items[i].Name,
			Properties: serviceTagProperties{
				ChangeNumber: serviceTagsChange, Region: items[i].Region,
				SystemService: items[i].SystemService, AddressPrefixes: items[i].AddressPrefixes,
			},
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}
