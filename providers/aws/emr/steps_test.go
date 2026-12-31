package emr_test

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

func TestListStepsAtMostTenIDs(t *testing.T) {
	m, _ := newMock(t, false)
	c := launch(t, m, true, steps("a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k")...)

	ids := map[string]bool{}
	for _, st := range c.Steps[:10] {
		ids[st.ID] = true
	}

	if got, err := m.ListSteps(t.Context(), c.ID, driver.StepFilter{IDs: ids}); err != nil || len(got) != 10 {
		t.Errorf("10 ids: %d steps, %v", len(got), err)
	}

	ids[c.Steps[10].ID] = true

	_, err := m.ListSteps(t.Context(), c.ID, driver.StepFilter{IDs: ids})
	wantValidation(t, "ListSteps", err, "at most 10 step ids")

	_, _, err = m.ListStepsPage(t.Context(), c.ID, driver.StepFilter{IDs: ids}, "")
	wantValidation(t, "ListStepsPage", err, "at most 10 step ids")
}

func TestCancelStepsWithOption(t *testing.T) {
	m, clock := newMock(t, true)
	c := launch(t, m, true, steps("a", "b", "c")...)

	clock.Advance(2 * time.Second)

	_, err := m.CancelStepsWithOption(t.Context(), c.ID, []string{c.Steps[2].ID}, "KILL")
	wantValidation(t, "option KILL", err, "stepCancellationOption")
	wantStates(t, m, c.ID, "RUNNING", "RUNNING", "PENDING", "PENDING")

	for i, option := range []string{"SEND_INTERRUPT", "TERMINATE_PROCESS"} {
		info, err := m.CancelStepsWithOption(t.Context(), c.ID, []string{c.Steps[i+1].ID}, option)
		if err != nil || len(info) != 1 || info[0].Status != "SUBMITTED" {
			t.Errorf("%s: %+v, %v", option, info, err)
		}
	}

	wantStates(t, m, c.ID, "RUNNING", "RUNNING", "CANCELLED", "CANCELLED")
}
