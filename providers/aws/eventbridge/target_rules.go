package eventbridge

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

var _ driver.TargetRuleFinder = (*Mock)(nil)

// ListRuleNamesByTarget implements driver.TargetRuleFinder.
func (m *Mock) ListRuleNamesByTarget(ctx context.Context, eventBus, targetARN string) ([]string, error) {
	if targetARN == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "Parameter TargetArn must be specified.")
	}

	rules, err := m.ListRules(ctx, eventBus)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(rules))

	for i := range rules {
		targets, err := m.ListTargets(ctx, eventBus, rules[i].Name)
		if err != nil {
			continue // deleted since ListRules
		}

		for j := range targets {
			if targets[j].ARN == targetARN {
				names = append(names, rules[i].Name)

				break
			}
		}
	}

	return names, nil
}
