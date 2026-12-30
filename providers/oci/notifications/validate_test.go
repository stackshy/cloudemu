package notifications_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// The library refuses what the API refuses, with the same message.
func TestInvalidInput(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"topic without a compartment", errOf(m.CreateOCITopic(ctx, driver.TopicConfig{Name: "a"})), "compartmentId is required"},
		{"topics by an unknown key", errOf(m.FindOCITopics(ctx, driver.OCITopicFilter{SortBy: "NAME"})),
			"sortBy must be TIMECREATED or LIFECYCLESTATE"},
		{"topics in an unknown order", errOf(m.FindOCITopics(ctx, driver.OCITopicFilter{SortOrder: "UP"})), "sortOrder must be ASC or DESC"},
		{"move of a topic to nowhere", errOf(m.ChangeOCITopicCompartment(ctx, "t", "", "")), "compartmentId is required"},
		{"subscription without a compartment", errOf(m.CreateSubscription(ctx, driver.OCISubscriptionSpec{TopicID: "t"})),
			"compartmentId is required"},
		{"subscription without a topic", errOf(m.CreateSubscription(ctx, driver.OCISubscriptionSpec{CompartmentID: "c"})),
			"topicId is required"},
		{"confirmation without a token", errOf(m.ConfirmSubscription(ctx, "s", "", "EMAIL")), "token is required"},
		{"unsubscribe without a protocol", m.UnsubscribeByToken(ctx, "s", "t", ""), "protocol is required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(tt.err))
			assert.Equal(t, tt.want, cerrors.Message(tt.err))
		})
	}
}

func TestFindOCITopics(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	for _, name := range []string{"alpha", "bravo"} {
		_, err := m.CreateOCITopic(ctx, driver.TopicConfig{Name: name, Scope: scope.Scope{Compartment: "c"}})
		require.NoError(t, err)
	}

	find := func(f driver.OCITopicFilter) []string {
		topics, err := m.FindOCITopics(ctx, f)
		require.NoError(t, err)

		names := make([]string, 0, len(topics))
		for i := range topics {
			names = append(names, topics[i].Name)
		}

		return names
	}

	assert.Equal(t, []string{"alpha", "bravo"}, find(driver.OCITopicFilter{CompartmentID: "c"}))
	assert.Equal(t, []string{"bravo", "alpha"}, find(driver.OCITopicFilter{CompartmentID: "c", SortOrder: "DESC"}))
	assert.Equal(t, []string{"bravo"}, find(driver.OCITopicFilter{CompartmentID: "c", Name: "bravo"}))
	assert.Empty(t, find(driver.OCITopicFilter{CompartmentID: "other"}))
	assert.Empty(t, find(driver.OCITopicFilter{LifecycleState: "DELETING"}))
}
