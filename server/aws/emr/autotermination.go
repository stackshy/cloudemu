package emr

import (
	"context"
	"net/http"
)

type clusterIDInput struct {
	ClusterID *string `json:"ClusterId"`
}

type putAutoTerminationPolicyInput struct {
	ClusterID             *string                `json:"ClusterId"`
	AutoTerminationPolicy *autoTerminationPolicy `json:"AutoTerminationPolicy"`
}

type getAutoTerminationPolicyOutput struct {
	AutoTerminationPolicy *autoTerminationPolicy `json:"AutoTerminationPolicy,omitempty"`
}

func (h *Handler) getAutoTerminationPolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *clusterIDInput) (any, error) {
		p, err := h.store.GetAutoTermination(deref(in.ClusterID))
		if err != nil {
			return nil, err
		}

		if p.IdleTimeout == nil {
			return getAutoTerminationPolicyOutput{}, nil
		}

		return getAutoTerminationPolicyOutput{AutoTerminationPolicy: &p}, nil
	})
}

func (h *Handler) putAutoTerminationPolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *putAutoTerminationPolicyInput) (any, error) {
		if in.AutoTerminationPolicy == nil {
			return nil, validationErrorf("1 validation error detected: Value null at 'autoTerminationPolicy' " +
				"failed to satisfy constraint: Member must not be null")
		}

		return struct{}{}, h.store.SetAutoTermination(deref(in.ClusterID), in.AutoTerminationPolicy)
	})
}

func (h *Handler) removeAutoTerminationPolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, _ context.Context, in *clusterIDInput) (any, error) {
		return struct{}{}, h.store.SetAutoTermination(deref(in.ClusterID), nil)
	})
}
