package aks

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const resourceTypeLocations = "locations"

// isVersionsPath reports whether rp is
// /subscriptions/{s}/providers/Microsoft.ContainerService/locations/{l}/kubernetesVersions.
func isVersionsPath(rp *azurearm.ResourcePath) bool {
	return rp.ResourceGroup == "" && strings.EqualFold(rp.ResourceType, resourceTypeLocations) &&
		strings.EqualFold(rp.SubResource, "kubernetesVersions") && rp.SubResourceName == ""
}

type versionList struct {
	Values []versionJSON `json:"values"`
}

type versionJSON struct {
	Version       string                      `json:"version"`
	IsDefault     bool                        `json:"isDefault,omitempty"`
	PatchVersions map[string]patchVersionJSON `json:"patchVersions"`
}

type patchVersionJSON struct {
	Upgrades []string `json:"upgrades"`
}

func (h *Handler) listKubernetesVersions(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	versions, err := h.be.ListKubernetesVersions(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := versionList{Values: make([]versionJSON, 0, len(versions))}

	for _, v := range versions {
		patches := make(map[string]patchVersionJSON, len(v.Patches))
		for _, p := range v.Patches {
			patches[p.Version] = patchVersionJSON{Upgrades: append([]string{}, p.Upgrades...)}
		}

		out.Values = append(out.Values, versionJSON{Version: v.Version, IsDefault: v.IsDefault, PatchVersions: patches})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}
