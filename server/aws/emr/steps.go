package emr

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// maxListStepIDs is how many step ids ListSteps accepts as a filter.
const maxListStepIDs = 10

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
		if len(in.StepIDs) > maxListStepIDs {
			return nil, cerrors.NewReasonf(cerrors.InvalidArgument, driver.ExValidation,
				"ListSteps accepts at most %d step ids.", maxListStepIDs)
		}

		f := stepFilter{States: stateSet(in.StepStates), IDs: stateSet(in.StepIDs)}

		steps, err := h.store.ListSteps(ctx, deref(in.ClusterID), f)
		if err != nil {
			return nil, err
		}

		items, marker, err := page(steps, in.Marker, newestFirst, func(st *step) string { return st.ID })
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
		// Both options end the same way here: a canceled step runs no process to
		// interrupt or kill.
		switch in.StepCancellationOption {
		case "", "SEND_INTERRUPT", "TERMINATE_PROCESS":
		default:
			return nil, cerrors.NewReason(cerrors.InvalidArgument, driver.ExValidation,
				"StepCancellationOption must be SEND_INTERRUPT or TERMINATE_PROCESS.")
		}

		info, err := h.store.CancelSteps(ctx, deref(in.ClusterID), in.StepIDs)
		if err != nil {
			return nil, err
		}

		return cancelStepsOutput{CancelStepsInfoList: info}, nil
	})
}
