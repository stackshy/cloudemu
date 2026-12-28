package rds

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type fakePublisher struct {
	mu   sync.Mutex
	msgs map[string][]string
	hook func()
}

func (f *fakePublisher) PublishExternal(_ context.Context, topic, msg string) error {
	if f.hook != nil {
		f.hook()
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.msgs == nil {
		f.msgs = map[string][]string{}
	}

	f.msgs[topic] = append(f.msgs[topic], msg)

	return nil
}

func (f *fakePublisher) got(topic string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.msgs[topic]...)
}

func newClockMock() (*Mock, *config.FakeClock) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAccountID("123456789012"))

	return New(opts), fc
}

func describeAll(t *testing.T, m *Mock, in rdsdriver.DescribeEventsInput) []rdsdriver.Event {
	t.Helper()

	evs, _, err := m.DescribeEvents(context.Background(), in)
	requireNoError(t, err)

	return evs
}

// TestEventTablePinsIDsCategoriesMessages pins every recorded event against the
// AWS "event categories and event messages" page.
func TestEventTablePinsIDsCategoriesMessages(t *testing.T) {
	want := map[string]eventDef{
		"RDS-EVENT-0005": {"db-instance", "creation", "DB instance created."},
		"RDS-EVENT-0003": {"db-instance", "deletion", "DB instance deleted."},
		"RDS-EVENT-0088": {"db-instance", "notification", "DB instance started."},
		"RDS-EVENT-0087": {"db-instance", "notification", "DB instance stopped."},
		"RDS-EVENT-0006": {"db-instance", "availability", "DB instance restarted."},
		"RDS-EVENT-0001": {"db-instance", "backup", "Backing up DB instance."},
		"RDS-EVENT-0002": {"db-instance", "backup", "Finished DB instance backup."},
		"RDS-EVENT-0043": {"db-instance", "restoration", "Restored from snapshot %s."},
		"RDS-EVENT-0019": {"db-instance", "restoration", "Restored from DB instance %s to %s."},
		"RDS-EVENT-0040": {"db-snapshot", "creation", "Creating manual snapshot."},
		"RDS-EVENT-0042": {"db-snapshot", "creation", "Manual snapshot created."},
		"RDS-EVENT-0041": {"db-snapshot", "deletion", "Deleted user snapshot."},
		"RDS-EVENT-0074": {"db-cluster-snapshot", "backup", "Creating manual cluster snapshot."},
		"RDS-EVENT-0075": {"db-cluster-snapshot", "backup", "Manual cluster snapshot created."},
		"RDS-EVENT-0170": {"db-cluster", "creation", "DB cluster created."},
		"RDS-EVENT-0071": {"db-cluster", "failover", "Completed failover to DB instance: %s."},
		"RDS-EVENT-0037": {"db-parameter-group", "configuration change", "Updated parameter %s to %s with apply method %s."},
		"RDS-EVENT-0012": {"db-instance", "configuration change", "Applying modification to database instance class."},
		"RDS-EVENT-0014": {"db-instance", "configuration change", "Finished applying modification to DB instance class."},
		"RDS-EVENT-0018": {"db-instance", "configuration change", "Applying modification to allocated storage."},
		"RDS-EVENT-0017": {"db-instance", "configuration change", "Finished applying modification to allocated storage."},
		"RDS-EVENT-0011": {"db-instance", "configuration change", "Updated to use DBParameterGroup %s."},
		"RDS-EVENT-0032": {"db-instance", "configuration change", "Enabled automated backups."},
		"RDS-EVENT-0028": {"db-instance", "configuration change", "Disabled automated backups."},
		"RDS-EVENT-0016": {"db-instance", "configuration change", "Reset master credentials."},
		"RDS-EVENT-0024": {"db-instance", "configuration change", "Applying modification to convert to a Multi-AZ DB instance."},
		"RDS-EVENT-0025": {"db-instance", "configuration change", "Finished applying modification to convert to a Multi-AZ DB instance."},
		"RDS-EVENT-0030": {"db-instance", "configuration change", "Applying modification to convert to a standard (Single-AZ) DB instance."},
		"RDS-EVENT-0029": {"db-instance", "configuration change", "Finished applying modification to convert to a standard (Single-AZ) DB instance."},
	}

	if len(eventDefs) != len(want) {
		t.Fatalf("eventDefs has %d entries, pinned table has %d", len(eventDefs), len(want))
	}

	for id, w := range want {
		if got := eventDefs[id]; got != w {
			t.Errorf("%s = %+v, want %+v", id, got, w)
		}
	}
}

func TestLifecycleRecordsEvents(t *testing.T) {
	ctx := context.Background()
	m, fc := newClockMock()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db1", Engine: "postgres", BackupRetentionPeriod: 1})
	requireNoError(t, err)
	requireNoError(t, m.StopInstance(ctx, "db1"))
	requireNoError(t, m.StartInstance(ctx, "db1"))
	requireNoError(t, m.RebootInstance(ctx, "db1"))

	fc.Advance(time.Minute)

	_, err = m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "snap1", InstanceID: "db1"})
	requireNoError(t, err)
	_, err = m.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{SnapshotID: "snap1", NewInstanceID: "db2"})
	requireNoError(t, err)
	requireNoError(t, m.DeleteSnapshot(ctx, "snap1"))
	requireNoError(t, m.DeleteInstance(ctx, "db2"))

	var got []string
	for _, e := range describeAll(t, m, rdsdriver.DescribeEventsInput{}) {
		got = append(got, e.SourceType+"/"+e.SourceIdentifier+": "+e.Message)
	}

	want := []string{
		"db-instance/db1: DB instance created.",
		"db-instance/db1: Backing up DB instance.",
		"db-instance/db1: Finished DB instance backup.",
		"db-instance/db1: DB instance stopped.",
		"db-instance/db1: DB instance started.",
		"db-instance/db1: DB instance restarted.",
		"db-snapshot/snap1: Creating manual snapshot.",
		"db-snapshot/snap1: Manual snapshot created.",
		"db-instance/db2: Restored from snapshot snap1.",
		"db-snapshot/snap1: Deleted user snapshot.",
		"db-instance/db2: DB instance deleted.",
	}

	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// SourceArn and category are populated.
	first := describeAll(t, m, rdsdriver.DescribeEventsInput{SourceType: "db-instance", SourceIdentifier: "db1"})[0]
	assertEqual(t, "arn:aws:rds:us-east-1:123456789012:db:db1", first.SourceARN)
	assertEqual(t, "creation", first.EventCategories[0])
}

func TestModifyClusterAndParameterGroupEvents(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockMock()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db1", Engine: "mysql", InstanceClass: "db.t3.micro"})
	requireNoError(t, err)

	multi := true
	_, err = m.ModifyInstance(ctx, "db1", rdsdriver.ModifyInstanceInput{
		ApplyImmediately: true, InstanceClass: "db.t3.small", AllocatedStorage: 50, MultiAZ: &multi,
	})
	requireNoError(t, err)

	// A deferred change emits nothing.
	_, err = m.ModifyInstance(ctx, "db1", rdsdriver.ModifyInstanceInput{InstanceClass: "db.t3.medium"})
	requireNoError(t, err)

	_, err = m.CreateDBParameterGroup(ctx, rdsdriver.ParameterGroupConfig{Name: "pg1", Family: "mysql8.0"})
	requireNoError(t, err)
	_, err = m.ModifyDBParameterGroup(ctx, "pg1", []rdsdriver.Parameter{{Name: "max_connections", Value: "99", ApplyMethod: "immediate"}})
	requireNoError(t, err)

	_, err = m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "c1", Engine: "aurora-mysql"})
	requireNoError(t, err)

	var msgs []string
	for _, e := range describeAll(t, m, rdsdriver.DescribeEventsInput{}) {
		msgs = append(msgs, e.Message)
	}

	got := strings.Join(msgs, "|")
	for _, w := range []string{
		"Applying modification to database instance class.|Finished applying modification to DB instance class.",
		"Applying modification to allocated storage.|Finished applying modification to allocated storage.",
		"Applying modification to convert to a Multi-AZ DB instance.|Finished applying modification to convert to a Multi-AZ DB instance.",
		"Updated parameter max_connections to 99 with apply method immediate.",
		"DB cluster created.",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in %q", w, got)
		}
	}

	if strings.Count(got, "Applying modification to database instance class.") != 1 {
		t.Errorf("deferred class change must not emit an event: %q", got)
	}
}

func TestDescribeEventsFilters(t *testing.T) {
	ctx := context.Background()
	m, fc := newClockMock()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "old", Engine: "mysql"})
	requireNoError(t, err)

	fc.Advance(2 * time.Hour)

	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "new", Engine: "mysql"})
	requireNoError(t, err)
	_, err = m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "s", InstanceID: "new"})
	requireNoError(t, err)

	// Default window is the past 60 minutes: the 2h-old event is hidden.
	for _, e := range describeAll(t, m, rdsdriver.DescribeEventsInput{}) {
		if e.SourceIdentifier == "old" {
			t.Fatalf("default window leaked old event %+v", e)
		}
	}

	// Duration widens it.
	if n := len(describeAll(t, m, rdsdriver.DescribeEventsInput{Duration: 180, SourceType: "db-instance"})); n < 2 {
		t.Fatalf("Duration=180 got %d events, want both instances", n)
	}

	// Explicit StartTime/EndTime win over Duration.
	start := fc.Now().Add(-3 * time.Hour)
	end := fc.Now().Add(-90 * time.Minute)
	evs := describeAll(t, m, rdsdriver.DescribeEventsInput{StartTime: start, EndTime: end})
	if len(evs) != 1 || evs[0].SourceIdentifier != "old" {
		t.Fatalf("StartTime/EndTime window: %+v", evs)
	}

	// Source and category filters.
	evs = describeAll(t, m, rdsdriver.DescribeEventsInput{SourceType: "db-snapshot", SourceIdentifier: "s", EventCategories: []string{"creation"}})
	if len(evs) != 2 {
		t.Fatalf("snapshot creation events = %d, want 2", len(evs))
	}

	if evs = describeAll(t, m, rdsdriver.DescribeEventsInput{EventCategories: []string{"deletion"}}); len(evs) != 0 {
		t.Fatalf("deletion filter: %+v", evs)
	}
}

func TestDescribeEventsValidationAndPaging(t *testing.T) {
	ctx := context.Background()
	m, fc := newClockMock()

	for _, in := range []rdsdriver.DescribeEventsInput{
		{Duration: 20161}, {Duration: -1}, {MaxRecords: 19}, {MaxRecords: 101}, {Marker: "not-base64!"},
		{StartTime: fc.Now(), EndTime: fc.Now().Add(-time.Hour)},
	} {
		if _, _, err := m.DescribeEvents(ctx, in); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%+v: want InvalidArgument, got %v", in, err)
		}
	}

	_, _, err := m.DescribeEvents(ctx, rdsdriver.DescribeEventsInput{SourceIdentifier: "x"})
	if err == nil || !strings.Contains(err.Error(), "SourceType") {
		t.Fatalf("SourceIdentifier without SourceType: %v", err)
	}

	for i := 0; i < 25; i++ {
		_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db" + string(rune('a'+i)), Engine: "mysql"})
		requireNoError(t, err)
	}

	page1, marker, err := m.DescribeEvents(ctx, rdsdriver.DescribeEventsInput{MaxRecords: 20})
	requireNoError(t, err)
	assertEqual(t, 20, len(page1))

	if marker == "" {
		t.Fatal("expected a Marker for the next page")
	}

	page2, marker2, err := m.DescribeEvents(ctx, rdsdriver.DescribeEventsInput{MaxRecords: 20, Marker: marker})
	requireNoError(t, err)
	assertEqual(t, 5, len(page2))
	assertEqual(t, "", marker2)
}

func TestEventLogCapDropsOldest(t *testing.T) {
	m, _ := newClockMock()

	for i := 0; i < maxEventLog+5; i++ {
		m.recordEvent(context.Background(), evInstanceCreated, "db"+itoa(i), "arn")
	}

	m.events.mu.Lock()
	defer m.events.mu.Unlock()

	assertEqual(t, maxEventLog, len(m.events.log))
	assertEqual(t, "db5", m.events.log[0].SourceIdentifier)
}

func itoa(i int) string {
	b, _ := json.Marshal(i)

	return string(b)
}

func TestSubscriptionDelivery(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockMock()
	pub := &fakePublisher{}
	m.SetSNSPublisher(pub)

	const topic = "arn:aws:sns:us-east-1:123456789012:t"

	mk := func(name string, cfg rdsdriver.EventSubscriptionConfig) {
		cfg.Name, cfg.SnsTopicARN = name, topic+"-"+name
		_, err := m.CreateEventSubscription(ctx, cfg)
		requireNoError(t, err)
	}
	mk("all", rdsdriver.EventSubscriptionConfig{Enabled: true})
	mk("disabled", rdsdriver.EventSubscriptionConfig{Enabled: false})
	mk("snapshots", rdsdriver.EventSubscriptionConfig{Enabled: true, SourceType: "db-snapshot"})
	mk("ids", rdsdriver.EventSubscriptionConfig{Enabled: true, SourceType: "db-instance", SourceIDs: []string{"other"}})
	mk("cats", rdsdriver.EventSubscriptionConfig{Enabled: true, EventCategories: []string{"deletion"}})

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db1", Engine: "mysql"})
	requireNoError(t, err)

	if n := len(pub.got(topic + "-all")); n == 0 {
		t.Fatal("all-events subscription got nothing")
	}

	for _, name := range []string{"disabled", "snapshots", "ids", "cats"} {
		if n := len(pub.got(topic + "-" + name)); n != 0 {
			t.Errorf("subscription %s delivered %d events, want 0", name, n)
		}
	}

	requireNoError(t, m.DeleteInstance(ctx, "db1"))

	if n := len(pub.got(topic + "-cats")); n != 1 {
		t.Fatalf("category subscription deliveries = %d, want 1", n)
	}

	var body map[string]string
	requireNoError(t, json.Unmarshal([]byte(pub.got(topic + "-all")[0]), &body))
	assertEqual(t, "db-instance", body["Event Source"])
	assertEqual(t, "db1", body["Source ID"])
	assertEqual(t, "RDS-EVENT-0005", body["Event ID"])
	assertEqual(t, "DB instance created.", body["Event Message"])
	assertEqual(t, "2025-01-01 00:00:00.000", body["Event Time"])
}

// TestDeliveryRunsAfterUnlock proves the publisher may call back into the Mock
// (SNS fan-out does) without deadlocking: events publish only after m.mu is
// released.
func TestDeliveryRunsAfterUnlock(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockMock()
	m.SetSNSPublisher(&fakePublisher{hook: func() { _, _ = m.DescribeInstances(ctx, nil) }})

	_, err := m.CreateEventSubscription(ctx, rdsdriver.EventSubscriptionConfig{Name: "s", SnsTopicARN: "arn:t", Enabled: true})
	requireNoError(t, err)

	done := make(chan struct{})

	go func() {
		defer close(done)

		ctx, end := lifecycle.Boundary(ctx)
		defer end()

		_, _ = m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db1", Engine: "mysql"})
		_ = m.StopInstance(ctx, "db1")
		_ = m.DeleteInstance(ctx, "db1")
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock: delivery ran under the provider lock")
	}
}

func TestEventsSurviveSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockMock()
	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db1", Engine: "mysql"})
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	m2, _ := newClockMock()
	requireNoError(t, m2.Restore(ctx, data))

	evs := describeAll(t, m2, rdsdriver.DescribeEventsInput{})
	if len(evs) == 0 || evs[0].Message != "DB instance created." {
		t.Fatalf("restored events: %+v", evs)
	}
}
