package emr

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

type modifyClusterInput struct {
	ClusterID            *string `json:"ClusterId"`
	StepConcurrencyLevel *int32  `json:"StepConcurrencyLevel"`
	ExtendedSupport      *bool   `json:"ExtendedSupport"`
}

type modifyClusterOutput struct {
	StepConcurrencyLevel int32 `json:"StepConcurrencyLevel"`
	ExtendedSupport      *bool `json:"ExtendedSupport,omitempty"`
}

type putManagedScalingPolicyInput struct {
	ClusterID            *string               `json:"ClusterId"`
	ManagedScalingPolicy *managedScalingPolicy `json:"ManagedScalingPolicy"`
}

type getManagedScalingPolicyOutput struct {
	ManagedScalingPolicy *managedScalingPolicy `json:"ManagedScalingPolicy,omitempty"`
}

type putAutoScalingPolicyInput struct {
	ClusterID         *string            `json:"ClusterId"`
	InstanceGroupID   *string            `json:"InstanceGroupId"`
	AutoScalingPolicy *autoScalingPolicy `json:"AutoScalingPolicy"`
}

type putAutoScalingPolicyOutput struct {
	ClusterID         string                        `json:"ClusterId"`
	ClusterArn        string                        `json:"ClusterArn"`
	InstanceGroupID   string                        `json:"InstanceGroupId"`
	AutoScalingPolicy *autoScalingPolicyDescription `json:"AutoScalingPolicy"`
}

type removeAutoScalingPolicyInput struct {
	ClusterID       *string `json:"ClusterId"`
	InstanceGroupID *string `json:"InstanceGroupId"`
}

// autoScalingPolicyDescription mirrors the SDK AutoScalingPolicyDescription.
type autoScalingPolicyDescription struct {
	Status statusWire `json:"Status"`
	autoScalingPolicy
}

// describeAutoScaling renders a group's scaling policy. A stored policy is
// always attached.
func describeAutoScaling(p *autoScalingPolicy) *autoScalingPolicyDescription {
	if p == nil {
		return nil
	}

	return &autoScalingPolicyDescription{Status: statusWire{State: "ATTACHED"}, autoScalingPolicy: *p}
}

// modifyCluster handles ModifyCluster.
func (h *Handler) modifyCluster(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *modifyClusterInput) (any, error) {
		c, err := h.store.ModifyCluster(ctx, deref(in.ClusterID), driver.ModifyClusterInput{
			StepConcurrencyLevel: in.StepConcurrencyLevel,
			ExtendedSupport:      in.ExtendedSupport,
		})
		if err != nil {
			return nil, err
		}

		return modifyClusterOutput{StepConcurrencyLevel: c.StepConcurrency, ExtendedSupport: c.ExtendedSupport}, nil
	})
}

// putManagedScalingPolicy handles PutManagedScalingPolicy.
func (h *Handler) putManagedScalingPolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *putManagedScalingPolicyInput) (any, error) {
		return struct{}{}, h.store.PutManagedScalingPolicy(ctx, deref(in.ClusterID), in.ManagedScalingPolicy)
	})
}

// getManagedScalingPolicy handles GetManagedScalingPolicy.
func (h *Handler) getManagedScalingPolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *clusterIDInput) (any, error) {
		p, err := h.store.GetManagedScalingPolicy(ctx, deref(in.ClusterID))
		if err != nil {
			return nil, err
		}

		return getManagedScalingPolicyOutput{ManagedScalingPolicy: p}, nil
	})
}

// removeManagedScalingPolicy handles RemoveManagedScalingPolicy.
func (h *Handler) removeManagedScalingPolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *clusterIDInput) (any, error) {
		return struct{}{}, h.store.RemoveManagedScalingPolicy(ctx, deref(in.ClusterID))
	})
}

// putAutoScalingPolicy handles PutAutoScalingPolicy.
func (h *Handler) putAutoScalingPolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *putAutoScalingPolicyInput) (any, error) {
		c, g, err := h.store.PutAutoScalingPolicy(ctx, deref(in.ClusterID), deref(in.InstanceGroupID), in.AutoScalingPolicy)
		if err != nil {
			return nil, err
		}

		return putAutoScalingPolicyOutput{
			ClusterID:         c.ID,
			ClusterArn:        c.ARN,
			InstanceGroupID:   g.ID,
			AutoScalingPolicy: describeAutoScaling(g.AutoScaling),
		}, nil
	})
}

// removeAutoScalingPolicy handles RemoveAutoScalingPolicy.
func (h *Handler) removeAutoScalingPolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *removeAutoScalingPolicyInput) (any, error) {
		return struct{}{}, h.store.RemoveAutoScalingPolicy(ctx, deref(in.ClusterID), deref(in.InstanceGroupID))
	})
}
