package memorydb

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mdbdriver "github.com/stackshy/cloudemu/v2/services/memorydb/driver"
)

func TestDescribeEventsFilters(t *testing.T) {
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	fc := config.NewFakeClock(start)
	m := New(config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAccountID("123456789012")))
	ctx := context.Background()

	// c1 at 0h, c2 at 360h, c3 at 362h, now 362h30m. c1 is past the 14 days.
	for _, c := range []struct {
		name string
		wait time.Duration
	}{{"c1", 360 * time.Hour}, {"c2", 2 * time.Hour}, {"c3", 30 * time.Minute}} {
		_, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: c.name, ACLName: "open-access"})
		requireNoError(t, err)
		fc.Advance(c.wait)
	}

	c2, c3 := start.Add(360*time.Hour), start.Add(362*time.Hour)

	tests := []struct {
		name   string
		filter mdbdriver.EventFilter
		want   []string
	}{
		{"default is the last hour", mdbdriver.EventFilter{}, []string{"c3"}},
		{"duration to the minute", mdbdriver.EventFilter{DurationMinutes: 150}, []string{"c2", "c3"}},
		{"duration one minute short", mdbdriver.EventFilter{DurationMinutes: 149}, []string{"c3"}},
		{"14 days at most", mdbdriver.EventFilter{DurationMinutes: math.MaxInt32}, []string{"c2", "c3"}},
		{"start older than 14 days", mdbdriver.EventFilter{StartTime: start}, []string{"c2", "c3"}},
		{"start at an event", mdbdriver.EventFilter{StartTime: c3}, []string{"c3"}},
		{"start and end", mdbdriver.EventFilter{StartTime: c2, EndTime: c3.Add(-time.Second)}, []string{"c2"}},
		{"end only", mdbdriver.EventFilter{EndTime: c2}, []string{"c2"}},
		{"end and duration", mdbdriver.EventFilter{EndTime: c3, DurationMinutes: 120}, []string{"c2", "c3"}},
		{"future end and long duration", mdbdriver.EventFilter{EndTime: c3.AddDate(5, 0, 0), DurationMinutes: math.MaxInt32}, []string{"c2", "c3"}},
		{"source name", mdbdriver.EventFilter{SourceName: "c2", DurationMinutes: 150}, []string{"c2"}},
		{"source type", mdbdriver.EventFilter{SourceType: mdbdriver.SourceTypeCluster}, []string{"c3"}},
		{"other source type", mdbdriver.EventFilter{SourceType: mdbdriver.SourceTypeACL}, nil},
		{"unknown source name", mdbdriver.EventFilter{SourceName: "ghost"}, nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			events, err := m.DescribeEvents(ctx, tc.filter)
			requireNoError(t, err)

			got := make([]string, 0, len(events))
			for _, e := range events {
				got = append(got, e.SourceName)
			}

			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}

			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			}
		})
	}

	if _, err := m.DescribeEvents(ctx, mdbdriver.EventFilter{SourceType: "bogus"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bogus source type: got %v, want InvalidArgument", err)
	}
}
