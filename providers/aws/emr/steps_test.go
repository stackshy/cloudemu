package emr_test

import (
	"testing"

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
