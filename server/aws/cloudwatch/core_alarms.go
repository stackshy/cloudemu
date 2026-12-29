package cloudwatch

import (
	"context"

	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// The cores in this file hold the PutMetricAlarm and SetAlarmState logic.
// The query and the CBOR codecs both call them.

// putMetricAlarmCore stores the alarm. thresholdSet reports whether the request
// carried a Threshold. window is the decoded EvaluationWindow, nil when the
// request left it out.
func (h *Handler) putMetricAlarmCore(
	ctx context.Context, cfg *mondriver.AlarmConfig, thresholdSet bool, window *evaluationWindowInput,
) error {
	w, err := window.toDriver()
	if err != nil {
		return err
	}

	cfg.ThresholdSet, cfg.EvaluationWindow = thresholdSet, w

	return h.monitoring.CreateAlarm(ctx, *cfg)
}

// floatOrZero returns *v, or 0 when v is nil.
func floatOrZero(v *float64) float64 {
	if v == nil {
		return 0
	}

	return *v
}

// alarmThreshold is the Threshold DescribeAlarms returns. An anomaly alarm
// has a band instead, so it has none.
func alarmThreshold(a *mondriver.AlarmInfo) *float64 {
	if a.ThresholdMetricID != "" {
		return nil
	}

	v := a.Threshold

	return &v
}

// setAlarmStateInput is the shared SetAlarmState request. Pointers tell an
// absent field from an empty one, since StateReason may be empty but not absent.
type setAlarmStateInput struct {
	AlarmName       *string `cbor:"AlarmName"`
	StateValue      *string `cbor:"StateValue"`
	StateReason     *string `cbor:"StateReason"`
	StateReasonData *string `cbor:"StateReasonData"`
}

// alarmStateReasonDataSetter is the AWS-local capability that stores
// StateReasonData with the new state.
type alarmStateReasonDataSetter interface {
	SetAlarmStateWithData(ctx context.Context, name, state, reason, reasonData string) error
}

// setAlarmStateCore sets the state of an alarm. A nil member is one the request
// left out, which the driver cannot tell from an empty one.
func (h *Handler) setAlarmStateCore(ctx context.Context, in *setAlarmStateInput) error {
	for _, f := range []struct {
		name string
		v    *string
	}{{"alarmName", in.AlarmName}, {"stateValue", in.StateValue}, {"stateReason", in.StateReason}} {
		if f.v == nil {
			return newWireError(errValidation, "1 validation error detected: Value null at '"+f.name+
				"' failed to satisfy constraint: Member must not be null")
		}
	}

	if setter, ok := h.monitoring.(alarmStateReasonDataSetter); ok {
		var data string
		if in.StateReasonData != nil {
			data = *in.StateReasonData
		}

		return setter.SetAlarmStateWithData(ctx, *in.AlarmName, *in.StateValue, *in.StateReason, data)
	}

	return h.monitoring.SetAlarmState(ctx, *in.AlarmName, *in.StateValue, *in.StateReason)
}
