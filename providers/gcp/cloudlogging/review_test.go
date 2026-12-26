package cloudlogging

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

func TestConcurrentFirstWritesKeepEveryEntry(t *testing.T) {
	const logs, writers, each = 20, 8, 15

	m, ctx := newTestMock(), context.Background()

	var wg sync.WaitGroup

	for l := range logs {
		for range writers {
			wg.Add(1)

			go func() {
				defer wg.Done()

				for range each {
					assert.NoError(t, m.WriteEntries(ctx, &driver.WriteEntriesRequest{Entries: []driver.GCPLogEntry{{
						LogName: "projects/p/logs/new-" + strconv.Itoa(l), TextPayload: "x",
					}}}))
				}
			}()
		}
	}

	wg.Wait()

	for l := range logs {
		got, _, err := m.ListEntries(ctx, &driver.ListEntriesRequest{
			ResourceNames: []string{"projects/p"}, Filter: fmt.Sprintf(`log_id("new-%d")`, l), PageSize: 1000,
		})
		require.NoError(t, err)
		assert.Len(t, got, writers*each, "log %d", l)
	}
}

func TestQueryHasAndDefaultedFields(t *testing.T) {
	entry := &driver.GCPLogEntry{
		LogName: "projects/p/logs/a", JSONPayload: map[string]any{"message": "hello", "ctx": map[string]any{"id": "7"}},
	}

	for filter, want := range map[string]bool{
		`jsonPayload:message`:    true,
		`jsonPayload:ctx`:        true,
		`jsonPayload:absent`:     false,
		`jsonPayload.ctx:id`:     true,
		`textPayload!="zz"`:      true,
		`textPayload="zz"`:       false,
		`textPayload:*`:          false,
		`jsonPayload.nope!="zz"`: false,
	} {
		n, err := parseFilter(filter)
		require.NoError(t, err, filter)
		assert.Equal(t, want, n.match(newRecord(entry)), filter)
	}
}

func TestDeleteBucketDeletesViews(t *testing.T) {
	m, ctx := newTestMock(), context.Background()

	_, err := m.CreateBucket(ctx, "p", "global", &driver.LogBucket{Name: "b1"})
	require.NoError(t, err)
	_, err = m.CreateView(ctx, "p", "global", "b1", &driver.LogView{Name: "v1"})
	require.NoError(t, err)
	require.NoError(t, m.DeleteBucket(ctx, "p", "global", "b1"))
	assert.False(t, m.views.Has(viewKey("p", "global", "b1", "v1")))
}

func TestSinkUpdateLeavesStoredDestination(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	m.sinks.Set(resourceKey("projects/p", "old"), &driver.LogSink{Name: "old", Destination: "somewhere-old"})

	got, err := m.UpdateSink(ctx, "projects/p", "old", &driver.SinkUpdate{SetFilter: true, Filter: "severity>=ERROR"})
	require.NoError(t, err)
	assert.Equal(t, "somewhere-old", got.Destination)

	_, err = m.UpdateSink(ctx, "projects/p", "old", &driver.SinkUpdate{SetDestination: true, Destination: "still-bad"})
	assert.Equal(t, errors.InvalidArgument, errors.GetCode(err))
}

func TestRestoreDefaultsOldMetricDescriptor(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	m.metrics.Set("k", &driver.LogBasedMetric{Name: "old"})

	data, err := m.Snapshot(ctx, true)
	require.NoError(t, err)

	restored := newTestMock()
	require.NoError(t, restored.Restore(ctx, data))

	got, ok := restored.metrics.Get("k")
	require.True(t, ok)
	assert.Equal(t, []string{"DELTA", "INT64", "1"}, []string{got.MetricKind, got.ValueType, got.Unit})
}

func TestConcurrentMetricUpserts(t *testing.T) {
	m := newTestMock()

	var wg sync.WaitGroup

	for range 16 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, err := m.UpdateLogMetric(context.Background(), testProject,
				&driver.LogBasedMetric{Name: "up", Filter: "severity>=ERROR"})
			assert.NoError(t, err)
		}()
	}

	wg.Wait()

	metrics, err := m.ListLogMetrics(context.Background(), testProject)
	require.NoError(t, err)
	assert.Len(t, metrics, 1)
}
