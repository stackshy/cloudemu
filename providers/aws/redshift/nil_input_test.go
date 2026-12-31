package redshift

import (
	"context"
	"testing"

	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestNilInputs pins that a Go caller can leave out an input: no filter for the
// lists, and an empty input, refused as such, for EnableLogging.
func TestNilInputs(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "wh", Tags: map[string]string{"env": "dev"}})
	requireNoError(t, err)

	events, err := m.DescribeEvents(ctx, nil)
	requireNoError(t, err)

	all, err := m.DescribeEvents(ctx, &rdbdriver.RedshiftEventsInput{})
	requireNoError(t, err)
	assertEqual(t, len(all), len(events))
	assertEqual(t, true, len(events) > 0)

	tagged, err := m.DescribeTaggedResources(ctx, nil)
	requireNoError(t, err)
	assertEqual(t, 1, len(tagged))
	assertEqual(t, "env", tagged[0].Key)

	_, nilErr := m.EnableLogging(ctx, "wh", nil)
	_, emptyErr := m.EnableLogging(ctx, "wh", &rdbdriver.RedshiftLoggingStatus{})

	assertError(t, emptyErr, true)
	assertError(t, nilErr, true)
	assertEqual(t, emptyErr.Error(), nilErr.Error())
}
