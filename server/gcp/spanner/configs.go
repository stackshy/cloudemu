package spanner

import (
	"net/http"

	sp "google.golang.org/api/spanner/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

// Path-segment counts of the instance configuration paths.
const (
	partsConfigOps = 4 // {p}/instanceConfigs/{c}/operations
)

func toWireInstanceConfig(in *spdriver.InstanceConfig) *sp.InstanceConfig {
	replicas := mapWire(in.Replicas, func(r *spdriver.Replica) *sp.ReplicaInfo {
		return &sp.ReplicaInfo{Location: r.Location, Type: r.Type, DefaultLeaderLocation: r.DefaultLeader}
	})

	return &sp.InstanceConfig{
		Name:          in.Name,
		DisplayName:   in.DisplayName,
		ConfigType:    "GOOGLE_MANAGED",
		QuorumType:    in.QuorumType,
		Replicas:      replicas,
		LeaderOptions: in.LeaderOptions,
	}
}

// serveInstanceConfigs serves instanceConfigs and their (always empty)
// operation collections: only user-managed configurations have operations.
func (h *Handler) serveInstanceConfigs(w http.ResponseWriter, r *http.Request, parts []string) {
	if r.Method != http.MethodGet {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "user-managed Spanner instance configurations are not emulated"))

		return
	}

	switch {
	case parts[1] == segConfigOperations && len(parts) == partsCollection:
		gcprest.WriteJSON(w, http.StatusOK, &sp.ListInstanceConfigOperationsResponse{})
	case parts[1] == segInstanceConfigs:
		h.serveInstanceConfig(w, r, parts)
	default:
		writeUnrecognized(w)
	}
}

func (h *Handler) serveInstanceConfig(w http.ResponseWriter, r *http.Request, parts []string) {
	project := parts[0]

	switch {
	case len(parts) == partsCollection:
		h.listInstanceConfigs(w, r, project)
	case len(parts) == partsItem:
		h.getInstanceConfig(w, r, "projects/"+project+"/"+segInstanceConfigs+"/"+parts[2])
	case len(parts) == partsConfigOps && parts[3] == segOperations:
		gcprest.WriteJSON(w, http.StatusOK, &sp.ListOperationsResponse{})
	default:
		writeUnrecognized(w)
	}
}

func (h *Handler) listInstanceConfigs(w http.ResponseWriter, r *http.Request, project string) {
	all, err := h.db.ListInstanceConfigs(r.Context(), project)
	if err != nil {
		writeErr(w, err)
		return
	}

	page, next, ok := paginate(w, r, mapWire(all, toWireInstanceConfig), func(c *sp.InstanceConfig) string { return c.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, &sp.ListInstanceConfigsResponse{InstanceConfigs: page, NextPageToken: next})
}

func (h *Handler) getInstanceConfig(w http.ResponseWriter, r *http.Request, name string) {
	cfg, err := h.db.GetInstanceConfig(r.Context(), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toWireInstanceConfig(cfg))
}
