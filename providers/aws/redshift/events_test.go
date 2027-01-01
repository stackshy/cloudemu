package redshift

import (
	"context"
	"strings"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type published struct{ topic, message string }

type fakeSNS struct{ got []published }

func (f *fakeSNS) PublishExternal(_ context.Context, topic, message string) error {
	f.got = append(f.got, published{topic, message})
	return nil
}

// eventIDs lists the IDs in the past hour for a source, oldest first.
func eventIDs(t *testing.T, m *Mock, sourceType, id string) string {
	t.Helper()

	evs, err := m.DescribeEvents(context.Background(), &rdbdriver.RedshiftEventsInput{SourceType: sourceType, SourceIdentifier: id})
	requireNoError(t, err)

	ids := make([]string, 0, len(evs))
	for i := range evs {
		ids = append(ids, strings.TrimPrefix(evs[i].EventID, "REDSHIFT-EVENT-"))
	}

	return strings.Join(ids, " ")
}

func requireFault(t *testing.T, err error, code string) {
	t.Helper()

	if cerrors.ReasonOf(err) != code {
		t.Fatalf("err = %v, want fault %s", err, code)
	}
}

func TestEventsFollowClusterLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", NodeType: "ra3.xlplus"})
	requireNoError(t, err)
	_, err = m.ModifyCluster(ctx, "c1", rdbdriver.ModifyInstanceInput{
		MasterUserPassword: "NewPassw0rd", VPCSecurityGroups: []string{"sg-1"}, NumberOfNodes: 2,
		Port: 5440, MaintenanceTrackName: "trailing",
	})
	requireNoError(t, err)
	requireNoError(t, m.RebootCluster(ctx, "c1"))
	_, err = m.PauseCluster(ctx, "c1")
	requireNoError(t, err)

	assertEqual(t, "2000 2002 2020 3679 4000 2006 3002 3000 3618 3619", eventIDs(t, m, "cluster", "c1"))

	_, err = m.ResumeCluster(ctx, "c1")
	requireNoError(t, err)
	requireNoError(t, m.DeleteClusterWithSnapshot(ctx, "c1", rdbdriver.FinalSnapshot{ID: "final"}))
	assertEqual(t, "2012 3005", eventIDs(t, m, "cluster-snapshot", "final"))

	evs, err := m.DescribeEvents(ctx, &rdbdriver.RedshiftEventsInput{SourceType: "cluster"})
	requireNoError(t, err)

	last := evs[len(evs)-1]
	assertEqual(t, "Amazon Redshift cluster 'c1' has been deleted at 2025-01-01 00:00 UTC. A final snapshot was saved.", last.Message)
	assertEqual(t, "INFO", last.Severity)

	_, err = m.CreateClusterParameterGroup(ctx, "pg", "redshift-1.0", "d", nil)
	requireNoError(t, err)
	_, err = m.ModifyClusterParameterGroup(ctx, "pg", []rdbdriver.Parameter{{Name: "require_ssl", Value: "true"}})
	requireNoError(t, err)
	requireNoError(t, m.DeleteClusterParameterGroup(ctx, "pg"))
	assertEqual(t, "1003 1002 1005 1004", eventIDs(t, m, "cluster-parameter-group", "pg"))
}

// A failed call must leave nothing on the timeline.
func TestEventsNotRecordedOnFailure(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", MasterUserPassword: "weak"})
	assertError(t, err, true)
	assertError(t, m.DeleteCluster(ctx, "nope"), true)

	evs, err := m.DescribeEvents(ctx, &rdbdriver.RedshiftEventsInput{})
	requireNoError(t, err)
	assertEqual(t, 0, len(evs))
}

func TestDescribeEventsWindowAndValidation(t *testing.T) {
	m, fc := newAsyncMock()
	ctx := context.Background()
	start := fc.Now()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)
	// "created" is not visible until the cluster is.
	assertEqual(t, "", eventIDs(t, m, "cluster", "c1"))

	fc.Advance(settle.DefaultClusterSettle)
	assertEqual(t, "2000", eventIDs(t, m, "cluster", "c1"))

	fc.Advance(2 * time.Hour)
	assertEqual(t, "", eventIDs(t, m, "cluster", "c1"))

	evs, err := m.DescribeEvents(ctx, &rdbdriver.RedshiftEventsInput{Duration: 180})
	requireNoError(t, err)
	assertEqual(t, 1, len(evs))

	evs, err = m.DescribeEvents(ctx, &rdbdriver.RedshiftEventsInput{StartTime: start, EndTime: start.Add(time.Second)})
	requireNoError(t, err)
	assertEqual(t, 0, len(evs))

	fc.Advance(15 * 24 * time.Hour)

	evs, err = m.DescribeEvents(ctx, &rdbdriver.RedshiftEventsInput{StartTime: start})
	requireNoError(t, err)
	assertEqual(t, 0, len(evs))

	for _, in := range []rdbdriver.RedshiftEventsInput{
		{SourceType: "bogus"}, {SourceIdentifier: "c1"}, {Duration: -1}, {Duration: 20161},
		{StartTime: start.Add(time.Hour), EndTime: start},
	} {
		_, err := m.DescribeEvents(ctx, &in)
		assertError(t, err, true)
	}
}

// A cluster deleted while it is still being created never becomes "created".
func TestDeleteWhileCreatingDropsCreatedEvent(t *testing.T) {
	m, fc := newAsyncMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)
	requireNoError(t, m.DeleteCluster(ctx, "c1"))
	fc.Advance(settle.DefaultClusterSettle)
	assertEqual(t, "2001", eventIDs(t, m, "cluster", "c1"))
}

func TestEventSubscriptionDelivery(t *testing.T) {
	m, fc := newAsyncMock()
	ctx := context.Background()
	sns := &fakeSNS{}
	m.SetSNSPublisher(sns)

	const topic = "arn:aws:sns:us-east-1:123456789012:t"

	enabled, disabled := true, false

	for _, s := range []rdbdriver.RedshiftEventSubscriptionConfig{
		{Name: "match", SourceType: "cluster", EventCategories: []string{"management"}, Enabled: &enabled},
		{Name: "off", Enabled: &disabled},
		{Name: "errors", Severity: "ERROR", Enabled: &enabled},
	} {
		s.SnsTopicARN = topic
		_, err := m.CreateEventSubscription(ctx, s)
		requireNoError(t, err)
	}

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)
	assertEqual(t, 0, len(sns.got))

	fc.Advance(settle.DefaultClusterSettle)
	m.Tick(ctx, fc.Now())

	if len(sns.got) != 1 || sns.got[0].topic != topic || !strings.Contains(sns.got[0].message, "REDSHIFT-EVENT-2000") {
		t.Fatalf("published = %+v, want one 2000 event", sns.got)
	}

	// Monitoring is not in the subscription's categories.
	requireNoError(t, m.RebootCluster(ctx, "c1"))
	assertEqual(t, 1, len(sns.got))
}
