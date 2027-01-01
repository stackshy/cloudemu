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
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *clusterIDInput) (any, error) {
		p, err := h.store.GetAutoTerminationPolicy(ctx, deref(in.ClusterID))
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
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *putAutoTerminationPolicyInput) (any, error) {
		return struct{}{}, h.store.PutAutoTerminationPolicy(ctx, deref(in.ClusterID), in.AutoTerminationPolicy)
	})
}

func (h *Handler) removeAutoTerminationPolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *clusterIDInput) (any, error) {
		return struct{}{}, h.store.RemoveAutoTerminationPolicy(ctx, deref(in.ClusterID))
	})
}
