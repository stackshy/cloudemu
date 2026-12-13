package eventlog

import (
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

type ev struct {
	ID int
	At time.Time
}

var base = time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // test fixture

func newLog(cp int) *Log[ev] {
	return New(Config{
		Cap: cp, Retention: 24 * time.Hour, DefaultWindowMinutes: 60, MaxDurationMinutes: 1440,
		MinRecords: 2, MaxRecords: 5, DefaultRecords: 5, MarkerPrefix: "t:",
	}, func(e *ev) time.Time { return e.At })
}

func ident(e ev) ev { return e }

func ids(es []ev) []int {
	out := make([]int, len(es))
	for i, e := range es {
		out[i] = e.ID
	}

	return out
}

func TestCapDropsOldest(t *testing.T) {
	l := newLog(3)
	for i := range 5 {
		l.Append(ev{i, base})
	}

	got := l.Entries()
	if len(got) != 3 || got[0].ID != 2 {
		t.Fatalf("entries = %v", got)
	}

	l.Replace([]ev{{1, base}, {2, base}, {3, base}, {4, base}})

	if got := l.Entries(); len(got) != 3 || got[0].ID != 2 {
		t.Fatalf("replace entries = %v", got)
	}
}

func TestWindowAndRetention(t *testing.T) {
	l := newLog(100)
	l.Append(ev{1, base.Add(-48 * time.Hour)})
	l.Append(ev{2, base.Add(-2 * time.Hour)})
	l.Append(ev{3, base.Add(-10 * time.Minute)})

	check := func(q Query, want ...int) {
		t.Helper()

		got, _, err := l.Query(base, &q, nil, ident)
		if err != nil {
			t.Fatal(err)
		}

		if g := ids(got); len(g) != len(want) || (len(g) > 0 && g[0] != want[0]) {
			t.Fatalf("query %+v = %v, want %v", q, g, want)
		}
	}

	check(Query{}, 3)
	check(Query{Duration: 180}, 2, 3)
	check(Query{StartTime: base.Add(-72 * time.Hour)}, 2, 3)
	check(Query{StartTime: base.Add(-3 * time.Hour), EndTime: base.Add(-1 * time.Hour)}, 2)
}

func TestPagingAndMarker(t *testing.T) {
	l := newLog(100)
	for i := range 7 {
		l.Append(ev{i, base})
	}

	q := Query{MaxRecords: 3}

	p1, m1, err := l.Query(base, &q, nil, ident)
	if err != nil || len(p1) != 3 || m1 == "" {
		t.Fatalf("p1=%v m=%q err=%v", p1, m1, err)
	}

	q.Marker = m1
	p2, m2, _ := l.Query(base, &q, nil, ident)
	q.Marker = m2
	p3, m3, _ := l.Query(base, &q, nil, ident)

	if len(p2) != 3 || len(p3) != 1 || m3 != "" || p3[0].ID != 6 {
		t.Fatalf("p2=%v p3=%v m3=%q", p2, p3, m3)
	}
}

func TestValidation(t *testing.T) {
	l := newLog(10)

	for name, q := range map[string]Query{
		"marker":       {Marker: "%%"},
		"foreign":      {Marker: "Zm9vOjE="},
		"negative":     {Marker: "dDotMQ=="},
		"max low":      {MaxRecords: 1},
		"max high":     {MaxRecords: 6},
		"duration":     {Duration: 1441},
		"neg duration": {Duration: -1},
		"start>end":    {StartTime: base, EndTime: base.Add(-time.Hour)},
	} {
		_, _, err := l.Query(base, &q, nil, ident)
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("%s: err = %v, want InvalidArgument", name, err)
		}
	}
}
