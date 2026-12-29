package emr

import (
	"context"
	"net/http"
	"time"
)

// addInstanceGroups handles AddInstanceGroups.
func (h *Handler) addInstanceGroups(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *addInstanceGroupsInput) (any, error) {
		c, ids, err := h.store.AddInstanceGroups(ctx, deref(in.JobFlowID), in.InstanceGroups)
		if err != nil {
			return nil, err
		}

		return addInstanceGroupsOutput{ClusterArn: c.ARN, JobFlowID: c.ID, InstanceGroupIDs: ids}, nil
	})
}

// modifyInstanceGroups handles ModifyInstanceGroups.
func (h *Handler) modifyInstanceGroups(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *modifyInstanceGroupsInput) (any, error) {
		if err := h.store.ModifyInstanceGroups(ctx, in.InstanceGroups); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

// listInstanceGroups handles ListInstanceGroups.
func (h *Handler) listInstanceGroups(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listInstanceGroupsInput) (any, error) {
		groups, err := h.store.ListInstanceGroups(ctx, deref(in.ClusterID))
		if err != nil {
			return nil, err
		}

		items, marker, err := page(groups, in.Marker, listOrder, func(g *instanceGroup) string { return g.ID })
		if err != nil {
			return nil, err
		}

		return listInstanceGroupsOutput{InstanceGroups: groupViews(items), Marker: marker}, nil
	})
}

// listInstances handles ListInstances with group id/type and state filters.
func (h *Handler) listInstances(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listInstancesInput) (any, error) {
		f := instanceFilter{
			GroupID:    deref(in.InstanceGroupID),
			GroupTypes: stateSet(in.InstanceGroupTypes),
			States:     stateSet(in.InstanceStates),
			FleetID:    deref(in.InstanceFleetID),
			FleetType:  in.InstanceFleetType,
		}

		insts, err := h.store.ListInstances(ctx, deref(in.ClusterID), f)
		if err != nil {
			return nil, err
		}

		items, marker, err := pageOf(insts, in.Marker, instancesPageSize, listOrder, func(i *instance) string { return i.ID })
		if err != nil {
			return nil, err
		}

		return listInstancesOutput{Instances: instanceViews(items), Marker: marker}, nil
	})
}

// listBootstrapActions handles ListBootstrapActions.
func (h *Handler) listBootstrapActions(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listBootstrapActionsInput) (any, error) {
		actions, err := h.store.ListBootstrapActions(ctx, deref(in.ClusterID))
		if err != nil {
			return nil, err
		}

		return listBootstrapActionsOutput{BootstrapActions: bootstrapViews(actions)}, nil
	})
}

// stateSet turns a list of filter values into a lookup set, or nil when empty.
func stateSet(values []string) map[string]bool {
	if len(values) == 0 {
		return nil
	}

	set := make(map[string]bool, len(values))
	for _, v := range values {
		set[v] = true
	}

	return set
}

// epochToTime converts an epoch-seconds filter value to a time, or nil.
func epochToTime(secs *float64) *time.Time {
	if secs == nil {
		return nil
	}

	t := time.Unix(0, int64(*secs*float64(time.Second))).UTC()

	return &t
}
