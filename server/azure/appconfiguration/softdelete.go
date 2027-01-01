package appconfiguration

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/appconfiguration/driver"
)

// The subscription-level paths of the service.
const (
	typeCheckName     = "checkNameAvailability"
	typeDeletedStores = "deletedConfigurationStores"
	typeLocations     = "locations"
	actionPurge       = "purge"

	// The deepest paths: {l}/checkNameAvailability and
	// {l}/deletedConfigurationStores/{name}/purge.
	checkNameMaxDepth = 2
	purgeMaxDepth     = 4
)

// isSubscriptionPath reports whether rp is a name check or a deleted-store
// path, which have no resource group.
func isSubscriptionPath(rp *azurearm.ResourcePath) bool {
	if rp.ResourceGroup != "" {
		return false
	}

	switch {
	case strings.EqualFold(rp.ResourceType, typeCheckName), strings.EqualFold(rp.ResourceType, typeDeletedStores):
		return rp.ResourceName == ""
	case strings.EqualFold(rp.ResourceType, typeLocations):
		return strings.EqualFold(rp.SubResource, typeCheckName) || strings.EqualFold(rp.SubResource, typeDeletedStores)
	default:
		return false
	}
}

// subscriptionDepth is the longest path served for the kind of call rp names.
func subscriptionDepth(rp *azurearm.ResourcePath) int {
	if strings.EqualFold(rp.SubResource, typeCheckName) {
		return checkNameMaxDepth
	}

	return purgeMaxDepth
}

func (h *Handler) serveSubscription(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, subscriptionDepth(rp)) {
		return
	}

	switch {
	case strings.EqualFold(rp.ResourceType, typeCheckName), strings.EqualFold(rp.SubResource, typeCheckName):
		h.checkName(w, r)
	case strings.EqualFold(rp.ResourceType, typeDeletedStores) && r.Method == http.MethodGet:
		h.listDeleted(w, r, rp)
	case rp.SubResourceAction == "" && rp.SubResourceName != "" && r.Method == http.MethodGet:
		h.getDeleted(w, r, rp)
	case strings.EqualFold(rp.SubResourceAction, actionPurge) && r.Method == http.MethodPost:
		h.purgeDeleted(w, r, rp)
	default:
		azurearm.WriteUnknownType(w, r, rp)
	}
}

func (h *Handler) checkName(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	var req checkNameRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	out, err := h.store.CheckName(r.Context(), req.Name)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, checkNameResponse{
		NameAvailable: out.Available, Reason: out.Reason, Message: out.Message,
	})
}

func (h *Handler) listDeleted(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	items, err := h.store.ListDeleted(r.Context(), rp.Subscription)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := deletedStoreList{Value: make([]deletedStoreResponse, 0, len(items))}
	for i := range items {
		out.Value = append(out.Value, toDeleted(&items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) getDeleted(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	s, err := h.store.GetDeleted(r.Context(), rp.Subscription, rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toDeleted(&s))
}

func (h *Handler) purgeDeleted(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	err := h.store.PurgeDeleted(r.Context(), rp.Subscription, rp.ResourceName, rp.SubResourceName)

	switch {
	case err == nil:
		w.WriteHeader(http.StatusOK)
	case cerrors.IsNotFound(err):
		// Purge Deleted answers 204 for a store that is not there:
		// https://learn.microsoft.com/rest/api/appconfiguration/configuration-stores/purge-deleted
		w.WriteHeader(http.StatusNoContent)
	default:
		azurearm.WriteCErr(w, err)
	}
}

func toDeleted(s *driver.ConfigurationStore) deletedStoreResponse {
	return deletedStoreResponse{
		ID: "/subscriptions/" + s.Subscription + "/providers/" + providerName + "/" + typeLocations + "/" + s.Location +
			"/" + typeDeletedStores + "/" + s.Name,
		Name: s.Name,
		Type: providerName + "/" + typeDeletedStores,
		Properties: deletedStoreProperties{
			ConfigurationStoreID:   s.ARMID(),
			Location:               s.Location,
			DeletionDate:           s.DeletionDate,
			ScheduledPurgeDate:     s.ScheduledPurgeDate,
			Tags:                   s.Tags,
			PurgeProtectionEnabled: s.EnablePurgeProtection != nil && *s.EnablePurgeProtection,
		},
	}
}
