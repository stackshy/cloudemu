package emr

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// addJobFlowSteps handles AddJobFlowSteps.
func (h *Handler) addJobFlowSteps(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *addJobFlowStepsInput) (any, error) {
		for i := range in.Steps {
			in.Steps[i].ExecutionRoleArn = deref(in.ExecutionRoleArn)
		}

		ids, err := h.store.AddJobFlowSteps(ctx, deref(in.JobFlowID), in.Steps)
		if err != nil {
			return nil, err
		}

		return addJobFlowStepsOutput{StepIDs: ids}, nil
	})
}

// listSteps handles ListSteps with StepStates/StepIds filters.
func (h *Handler) listSteps(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listStepsInput) (any, error) {
		f := stepFilter{States: stateSet(in.StepStates), IDs: stateSet(in.StepIDs)}

		items, marker, err := h.stepsPage(ctx, deref(in.ClusterID), f, deref(in.Marker))
		if err != nil {
			return nil, err
		}

		return listStepsOutput{Steps: stepSummaries(items), Marker: marker}, nil
	})
}

// describeStep handles DescribeStep.
func (h *Handler) describeStep(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *describeStepInput) (any, error) {
		st, err := h.store.DescribeStep(ctx, deref(in.ClusterID), deref(in.StepID))
		if err != nil {
			return nil, err
		}

		return describeStepOutput{Step: toStepWire(st)}, nil
	})
}

// cancelSteps handles CancelSteps.
func (h *Handler) cancelSteps(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *cancelStepsInput) (any, error) {
		info, err := h.cancel(ctx, in)
		if err != nil {
			return nil, err
		}

		return cancelStepsOutput{CancelStepsInfoList: info}, nil
	})
}

// cancel hands the request to the driver. A driver without StepCanceler can
// only cancel with the default option.
func (h *Handler) cancel(ctx context.Context, in *cancelStepsInput) ([]cancelStepsInfoWire, error) {
	if in.StepCancellationOption == "" {
		return h.store.CancelSteps(ctx, deref(in.ClusterID), in.StepIDs)
	}

	c, ok := h.store.(driver.StepCanceler)
	if !ok {
		return nil, cerrors.New(cerrors.Unimplemented, "this driver does not support StepCancellationOption")
	}

	return c.CancelStepsWithOption(ctx, deref(in.ClusterID), in.StepIDs, in.StepCancellationOption)
}
