package eventbridge

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

func TestRuleTriggerRules(t *testing.T) {
	m, _ := newTestMock()

	refused := func(name, reason, message, pattern string) drivertest.Refusal {
		return drivertest.Refusal{Name: name, Reason: reason, Message: message, Call: func() error {
			_, err := m.PutRule(context.Background(), &driver.RuleConfig{Name: "r", EventPattern: pattern})

			return err
		}}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		refused("no trigger", "", "Parameter(s) EventPattern or ScheduleExpression must be specified.", ""),
		refused("bad pattern", "InvalidEventPatternException",
			`Event pattern is not valid. Reason: "source" must be an object or an array`, `{"source":"my.app"}`),
	})
}
