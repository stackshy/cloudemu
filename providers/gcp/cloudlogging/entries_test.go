package cloudlogging

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

const entriesLog = "projects/" + testProject + "/logs/app"

func write(m *Mock, entries ...driver.GCPLogEntry) error {
	return m.WriteEntries(context.Background(), &driver.WriteEntriesRequest{LogName: entriesLog, Entries: entries})
}

func list(t *testing.T, m *Mock, filter string, names ...string) []driver.GCPLogEntry {
	t.Helper()

	if len(names) == 0 {
		names = []string{"projects/" + testProject}
	}

	out, _, err := m.ListEntries(context.Background(), &driver.ListEntriesRequest{ResourceNames: names, Filter: filter})
	require.NoError(t, err)

	return out
}

func TestWriteEntriesValidation(t *testing.T) {
	m := newTestMock()
	future := m.opts.Clock.Now().Add(48 * time.Hour)
	labels := map[string]string{}

	for i := range maxLabels + 1 {
		labels[strings.Repeat("k", i+1)] = "v"
	}

	for name, e := range map[string]driver.GCPLogEntry{
		"oversized":    {TextPayload: strings.Repeat("x", maxEntryBytes)},
		"future":       {Timestamp: future},
		"severity":     {Severity: "LOUD"},
		"labels":       {Labels: labels},
		"bad log name": {LogName: "app"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.True(t, errors.IsInvalidArgument(write(m, e)))
		})
	}

	err := m.WriteEntries(context.Background(), &driver.WriteEntriesRequest{SizeBytes: maxRequestBytes + 1})
	assert.True(t, errors.IsInvalidArgument(err))
}

func TestWriteEntriesPartialSuccessAndDryRun(t *testing.T) {
	m := newTestMock()
	entries := []driver.GCPLogEntry{{TextPayload: "ok"}, {Severity: "LOUD"}}

	require.Error(t, write(m, entries...))
	assert.Empty(t, list(t, m, ""), "nothing is written without partialSuccess")

	req := &driver.WriteEntriesRequest{LogName: entriesLog, Entries: entries, PartialSuccess: true, DryRun: true}

	partial, ok := errors.DetailOf[driver.EntryFailures](m.WriteEntries(context.Background(), req))
	require.True(t, ok)
	assert.Contains(t, partial.Entries, 1)
	assert.Empty(t, list(t, m, ""), "dryRun writes nothing")

	req.DryRun = false
	require.Error(t, m.WriteEntries(context.Background(), req))
	assert.Len(t, list(t, m, ""), 1)
}

func TestListEntriesValidationAndPaging(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	for _, req := range []driver.ListEntriesRequest{
		{},
		{ResourceNames: []string{"p"}},
		{ResourceNames: []string{"projects/p"}, PageSize: -1},
		{ResourceNames: []string{"projects/p"}, OrderBy: "severity"},
		{ResourceNames: []string{"projects/p"}, PageToken: "!!"},
		{ResourceNames: []string{"projects/p"}, Filter: "severity>="},
	} {
		_, _, err := m.ListEntries(ctx, &req)
		assert.True(t, errors.IsInvalidArgument(err), "%+v: %v", req, err)
	}

	for range defaultPageSize + 1 {
		require.NoError(t, write(m, driver.GCPLogEntry{TextPayload: "x"}))
	}

	page, next, err := m.ListEntries(ctx, &driver.ListEntriesRequest{ResourceNames: []string{"projects/" + testProject}})
	require.NoError(t, err)
	assert.Len(t, page, defaultPageSize)
	assert.NotEmpty(t, next)
}

func TestExclusionsAndSinkRouting(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateExclusion(ctx, testProject, &driver.LogExclusion{Name: "no-debug", Filter: "severity<INFO"})
	require.NoError(t, err)
	require.NoError(t, write(m, driver.GCPLogEntry{Severity: "DEBUG"}, driver.GCPLogEntry{Severity: "ERROR"}))
	assert.Len(t, list(t, m, ""), 1, "excluded entries are not stored")

	// A sink into a custom bucket still receives what _Default excludes.
	_, err = m.CreateBucket(ctx, testProject, "global", &driver.LogBucket{Name: "debug"})
	require.NoError(t, err)
	_, err = m.CreateSink(ctx, testProject, &driver.LogSink{
		Name: "to-bucket", Filter: "severity=DEBUG",
		Destination: "logging.googleapis.com/projects/" + testProject + "/locations/global/buckets/debug",
	})
	require.NoError(t, err)
	require.NoError(t, write(m, driver.GCPLogEntry{Severity: "DEBUG"}))

	view := "projects/" + testProject + "/locations/global/buckets/debug/views/_AllLogs"
	assert.Len(t, list(t, m, "", view), 1)

	_, err = m.UpdateExclusion(ctx, testProject, "no-debug", &driver.ExclusionUpdate{})
	assert.True(t, errors.IsInvalidArgument(err), "an empty mask is rejected")
	require.NoError(t, m.DeleteExclusion(ctx, testProject, "no-debug"))
	assert.True(t, errors.IsNotFound(m.DeleteExclusion(ctx, testProject, "no-debug")))
}

func TestSystemSinksAreProtected(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	assert.True(t, errors.IsFailedPrecondition(m.DeleteSink(ctx, testProject, "_Default")))
	_, err := m.UpdateSink(ctx, testProject, "_Required", &driver.SinkUpdate{Disabled: true, SetDisabled: true})
	assert.True(t, errors.IsFailedPrecondition(err))
}

func TestViews(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	views, err := m.ListViews(ctx, testProject, "global", "_Default")
	require.NoError(t, err)
	assert.Len(t, views, 2)

	_, err = m.CreateView(ctx, testProject, "global", "_Default", &driver.LogView{Name: "v", Filter: "severity=ERROR"})
	assert.True(t, errors.IsInvalidArgument(err))

	_, err = m.CreateView(ctx, testProject, "global", "_Default",
		&driver.LogView{Name: "v", Filter: `resource.type="gce_instance" AND NOT LOG_ID("stdout")`})
	require.NoError(t, err)

	require.NoError(t, write(m,
		driver.GCPLogEntry{Resource: &driver.MonitoredResource{Type: "gce_instance"}},
		driver.GCPLogEntry{TextPayload: "global"}))
	assert.Len(t, list(t, m, "", "projects/"+testProject+"/locations/global/buckets/_Default/views/v"), 1)

	assert.True(t, errors.IsFailedPrecondition(m.DeleteView(ctx, testProject, "global", "_Default", "_AllLogs")))
	require.NoError(t, m.DeleteView(ctx, testProject, "global", "_Default", "v"))
	_, err = m.GetView(ctx, testProject, "global", "nope", "v")
	assert.True(t, errors.IsNotFound(err))
}

func TestMetricAndBucketValidation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	for _, mm := range []driver.LogBasedMetric{
		{Name: "bad name", Filter: "severity=ERROR"},
		{Name: "m", Filter: "severity>="},
		{Name: "m", Filter: "severity=ERROR", ValueType: "DISTRIBUTION"},
		{Name: "m", Filter: "severity=ERROR", ValueExtractor: "jsonPayload.x"},
	} {
		_, err := m.CreateLogMetric(ctx, testProject, &mm)
		assert.True(t, errors.IsInvalidArgument(err), "%+v", mm)
	}

	_, err := m.CreateBucket(ctx, testProject, "global", &driver.LogBucket{Name: "b", RetentionDays: 3651})
	assert.True(t, errors.IsInvalidArgument(err))
}

func TestMetricDescriptorDefaultsSurviveRestore(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	_, err := src.CreateLogMetric(ctx, testProject, &driver.LogBasedMetric{Name: "m", Filter: "severity=ERROR"})
	require.NoError(t, err)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, seg))

	got, err := dst.GetLogMetric(ctx, testProject, "m")
	require.NoError(t, err)
	assert.Equal(t, []string{"DELTA", "INT64", "1"}, []string{got.MetricKind, got.ValueType, got.Unit})
}

func TestUniqueWriterIdentityUsesProjectNumber(t *testing.T) {
	m := newTestMock()
	m.SetProjectNumbers(func(string) string { return "4242" })

	s, err := m.CreateSink(context.Background(), testProject, &driver.LogSink{
		Name: "s", Destination: "storage.googleapis.com/bkt", WriterIdentity: driver.UniqueWriterIdentity,
	})
	require.NoError(t, err)
	assert.Equal(t, "serviceAccount:service-4242@gcp-sa-logging.iam.gserviceaccount.com", s.WriterIdentity)
}

func TestBucketIndexConfigValidation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	valid := []driver.LogIndexConfig{
		{FieldPath: "jsonPayload.status", Type: "INDEX_TYPE_INTEGER"},
		{FieldPath: "jsonPayload.user", Type: "INDEX_TYPE_STRING"},
	}

	b, err := m.CreateBucket(ctx, testProject, "global", &driver.LogBucket{Name: "ok", IndexConfigs: valid})
	require.NoError(t, err)
	assert.Equal(t, valid, b.IndexConfigs)

	for name, tc := range map[string]struct {
		index driver.LogIndexConfig
		want  string
	}{
		"empty path":       {driver.LogIndexConfig{Type: "INDEX_TYPE_STRING"}, "index_configs[1].field_path"},
		"no type":          {driver.LogIndexConfig{FieldPath: "jsonPayload.a"}, "index_configs[1].type"},
		"unspecified type": {driver.LogIndexConfig{FieldPath: "jsonPayload.a", Type: "INDEX_TYPE_UNSPECIFIED"}, "index_configs[1].type"},
		"unknown type":     {driver.LogIndexConfig{FieldPath: "jsonPayload.a", Type: "BOGUS_INDEX_TYPE"}, "BOGUS_INDEX_TYPE"},
	} {
		t.Run(name, func(t *testing.T) {
			bad := []driver.LogIndexConfig{valid[0], tc.index}

			_, err := m.CreateBucket(ctx, testProject, "global", &driver.LogBucket{Name: "bad", IndexConfigs: bad})
			assert.True(t, errors.IsInvalidArgument(err), "create: %v", err)
			assert.ErrorContains(t, err, tc.want)

			_, err = m.UpdateBucket(ctx, testProject, "global", "ok", &driver.BucketUpdate{IndexConfigs: bad, SetIndexConfigs: true})
			assert.True(t, errors.IsInvalidArgument(err), "update: %v", err)
			assert.ErrorContains(t, err, tc.want)
		})
	}

	b, err = m.GetBucket(ctx, testProject, "global", "ok")
	require.NoError(t, err)
	assert.Equal(t, valid, b.IndexConfigs, "a rejected update must not change the bucket")

	b, err = m.UpdateBucket(ctx, testProject, "global", "ok", &driver.BucketUpdate{SetIndexConfigs: true})
	require.NoError(t, err)
	assert.Empty(t, b.IndexConfigs)
}

func TestWriteEntriesRejectsTwoPayloads(t *testing.T) {
	m := newTestMock()
	object := map[string]any{"a": 1}

	for name, tc := range map[string]struct {
		entry driver.GCPLogEntry
		want  string
	}{
		"empty text and json":  {driver.GCPLogEntry{TextPayloadSet: true, JSONPayload: object}, "Cannot set 'jsonPayload'"},
		"empty text and proto": {driver.GCPLogEntry{TextPayloadSet: true, ProtoPayload: object}, "Cannot set 'protoPayload'"},
		"text and json":        {driver.GCPLogEntry{TextPayload: "hi", JSONPayload: object}, "Cannot set 'jsonPayload'"},
		"text and proto":       {driver.GCPLogEntry{TextPayload: "hi", ProtoPayload: object}, "Cannot set 'protoPayload'"},
		"json and proto":       {driver.GCPLogEntry{JSONPayload: object, ProtoPayload: object}, "Cannot set 'protoPayload'"},
		"empty json":           {driver.GCPLogEntry{TextPayload: "hi", JSONPayload: map[string]any{}}, "Cannot set 'jsonPayload'"},
	} {
		t.Run(name, func(t *testing.T) {
			// The request does not parse, so partialSuccess stores nothing either.
			err := m.WriteEntries(context.Background(), &driver.WriteEntriesRequest{
				LogName: entriesLog, PartialSuccess: true,
				Entries: []driver.GCPLogEntry{{TextPayload: "fine"}, tc.entry},
			})
			assert.True(t, errors.IsInvalidArgument(err), "%v", err)
			assert.ErrorContains(t, err, "entries[1]")
			assert.ErrorContains(t, err, tc.want)
		})
	}

	assert.Empty(t, list(t, m, ""))

	require.NoError(t, write(m,
		driver.GCPLogEntry{TextPayload: "hi"}, driver.GCPLogEntry{JSONPayload: object},
		driver.GCPLogEntry{ProtoPayload: object}, driver.GCPLogEntry{Severity: "INFO"}))
	assert.Len(t, list(t, m, ""), 4)
}

func TestWriteEntriesTruncatesLabels(t *testing.T) {
	m := newTestMock()
	fits, value := strings.Repeat("f", maxLabelKeyBytes), strings.Repeat("v", maxLabelValueBytes)

	require.NoError(t, write(m, driver.GCPLogEntry{Labels: map[string]string{
		fits:                           value,
		strings.Repeat("k", 600):       value + "v",
		strings.Repeat("é", 300):       "two byte runes",
		"x" + strings.Repeat("é", 300): "odd offset",
	}}))

	assert.Equal(t, map[string]string{
		fits:                                   value,
		strings.Repeat("k", 509) + "...":       value[:len(value)-3] + "...",
		strings.Repeat("é", 254) + "...":       "two byte runes",
		"x" + strings.Repeat("é", 254) + "...": "odd offset",
	}, list(t, m, "")[0].Labels)
}

func TestMetricDescriptorValidation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	extract := map[string]string{"k": "EXTRACT(labels.k)"}

	for name, tc := range map[string]struct {
		metric driver.LogBasedMetric
		want   string
	}{
		"unknown kind":       {driver.LogBasedMetric{MetricKind: "TOTALLY_FAKE"}, "TOTALLY_FAKE"},
		"unknown value type": {driver.LogBasedMetric{ValueType: "BOGUS_TYPE"}, "BOGUS_TYPE"},
		"gauge":              {driver.LogBasedMetric{MetricKind: "GAUGE", ValueType: "INT64"}, "GAUGE"},
		"cumulative":         {driver.LogBasedMetric{MetricKind: "CUMULATIVE"}, "CUMULATIVE"},
		"double":             {driver.LogBasedMetric{MetricKind: "DELTA", ValueType: "DOUBLE"}, "DOUBLE"},
		"label type": {driver.LogBasedMetric{
			LabelExtractors: extract, Labels: []driver.MetricLabel{{Key: "k", ValueType: "BOGUS"}},
		}, "labels[0].value_type"},
		"label double": {driver.LogBasedMetric{
			LabelExtractors: extract, Labels: []driver.MetricLabel{{Key: "k", ValueType: "DOUBLE"}},
		}, "labels[0].value_type"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.metric.Name, tc.metric.Filter = "bad", "severity>=INFO"

			_, err := m.CreateLogMetric(ctx, testProject, &tc.metric)
			assert.True(t, errors.IsInvalidArgument(err), "%v", err)
			assert.ErrorContains(t, err, tc.want)
		})
	}

	for _, labelType := range []string{"", "STRING", "BOOL", "INT64"} {
		_, err := m.CreateLogMetric(ctx, testProject, &driver.LogBasedMetric{
			Name: "ok" + labelType, Filter: "severity>=INFO", MetricKind: "DELTA", ValueType: "INT64",
			LabelExtractors: extract, Labels: []driver.MetricLabel{{Key: "k", ValueType: labelType}},
		})
		require.NoError(t, err)
	}

	// The unspecified enum values are the proto defaults: the same as unset.
	mm, err := m.CreateLogMetric(ctx, testProject, &driver.LogBasedMetric{
		Name: "unspecified", Filter: "severity>=INFO",
		MetricKind: "METRIC_KIND_UNSPECIFIED", ValueType: "VALUE_TYPE_UNSPECIFIED",
	})
	require.NoError(t, err)
	assert.Equal(t, "DELTA", mm.MetricKind)
	assert.Equal(t, "INT64", mm.ValueType)
}

func TestUpdateViewWithoutMask(t *testing.T) {
	m, ctx := newTestMock(), context.Background()

	_, err := m.CreateView(ctx, testProject, "global", "_Default",
		&driver.LogView{Name: "v", Description: "old", Filter: `resource.type="gce_instance"`})
	require.NoError(t, err)

	v, err := m.UpdateView(ctx, testProject, "global", "_Default", "v", &driver.LogView{Description: "new"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "new", v.Description)
	assert.Empty(t, v.Filter)
}

func TestBucketIndexCount(t *testing.T) {
	m, ctx := newTestMock(), t.Context()
	indexes := make([]driver.LogIndexConfig, 21)
	for i := range indexes {
		indexes[i] = driver.LogIndexConfig{FieldPath: fmt.Sprintf("jsonPayload.field%d", i), Type: "INDEX_TYPE_STRING"}
	}

	_, err := m.CreateBucket(ctx, testProject, "global", &driver.LogBucket{Name: "logs", IndexConfigs: indexes})
	assert.True(t, errors.IsInvalidArgument(err), "create: %v", err)
	_, err = m.CreateBucket(ctx, testProject, "global", &driver.LogBucket{Name: "logs", IndexConfigs: indexes[:20]})
	require.NoError(t, err)

	update := &driver.BucketUpdate{SetIndexConfigs: true, IndexConfigs: indexes[:20]}
	_, err = m.UpdateBucket(ctx, testProject, "global", "_Default", update)
	require.NoError(t, err)

	update.IndexConfigs = indexes
	_, err = m.UpdateBucket(ctx, testProject, "global", "_Default", update)
	assert.True(t, errors.IsInvalidArgument(err), "update: %v", err)

	got, err := m.GetBucket(ctx, testProject, "global", "_Default")
	require.NoError(t, err)
	assert.Equal(t, indexes[:20], got.IndexConfigs)
}

func TestEmptyTextPayloadRoundTrip(t *testing.T) {
	m := newTestMock()
	require.NoError(t, write(m, driver.GCPLogEntry{TextPayloadSet: true}))
	got := list(t, m, "")
	require.Len(t, got, 1)
	assert.True(t, got[0].TextPayloadSet)
	assert.Empty(t, got[0].TextPayload)
}
