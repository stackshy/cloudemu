package eventbridge

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

func TestListRuleNamesByTarget(t *testing.T) {
	const queue = "arn:aws:sqs:us-east-1:123456789012:q"

	m, _ := newTestMock()
	ctx := context.Background()

	for _, name := range []string{"b", "a", "unused"} {
		_, err := m.PutRule(ctx, &driver.RuleConfig{Name: name, ScheduleExpression: "rate(5 minutes)"})
		require.NoError(t, err)
	}

	for _, name := range []string{"b", "a"} {
		require.NoError(t, m.PutTargets(ctx, "", name, []driver.Target{{ID: "1", ARN: queue}, {ID: "2", ARN: queue}}))
	}

	names, err := m.ListRuleNamesByTarget(ctx, "", queue)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, names)

	_, err = m.ListRuleNamesByTarget(ctx, "none", queue)
	assert.True(t, errors.IsNotFound(err))

	_, err = m.ListRuleNamesByTarget(ctx, "none", "")
	assert.True(t, errors.IsInvalidArgument(err))
}

func TestEmptyNameIsTheDefaultBus(t *testing.T) {
	m, _ := newTestMock()

	bus, err := m.GetEventBus(context.Background(), "")
	require.NoError(t, err)
	assert.Equal(t, defaultBusName, bus.Name)
}
