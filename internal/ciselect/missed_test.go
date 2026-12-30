package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

const redLog = "2026-12-28T21:00:00Z ok  \tgithub.com/stackshy/cloudemu/v2/persist\t1.0s\n" +
	"2026-12-28T21:00:01Z FAIL\tgithub.com/stackshy/cloudemu/v2/server/gcp/gcs\t2.0s\n" +
	"2026-12-28T21:00:02Z FAIL\tgithub.com/stackshy/cloudemu/v2/providers/aws/s3 [build failed]\n" +
	"2026-12-28T21:00:02Z FAIL\tgithub.com/stackshy/cloudemu/v2/contrib/server\t3.0s\n" +
	"2026-12-28T21:00:02Z FAIL\tgithub.com/stackshy/cloudemu/contrib/realengine/redis\t3.0s\n" +
	"2026-12-28T21:00:03Z FAIL\n"

// TestRedJobs reads the red jobs of a run without its gates.
func TestRedJobs(t *testing.T) {
	get := func(_ context.Context, path string) ([]byte, error) {
		if path == "jobs/7/logs" {
			return []byte(redLog), nil
		}

		return []byte(`{"jobs":[{"id":7,"name":"Test (2/6)","conclusion":"failure"},{"id":8,"name":"Lint","conclusion":"success"},` +
			`{"id":9,"name":"Real-user (gcp)","conclusion":"cancelled"},{"id":10,"name":"Test","conclusion":"failure"}]}`), nil
	}

	reds, err := redJobs(t.Context(), get, "1")
	if err != nil {
		t.Fatal(err)
	}

	if len(reds) != 2 || reds[1].name != "Real-user (gcp)" || !slices.Equal(reds[0].packages,
		[]string{"contrib/realengine/redis", "contrib/server", "providers/aws/s3", "server/gcp/gcs"}) {
		t.Fatalf("red jobs = %+v", reds)
	}
}

// TestRedJobsFailsLoud: no answer of the API is an error, never an empty report.
func TestRedJobsFailsLoud(t *testing.T) {
	want := errors.New("down")

	if _, err := redJobs(t.Context(), func(context.Context, string) ([]byte, error) { return nil, want }, "1"); !errors.Is(err, want) {
		t.Fatalf("err = %v", err)
	}
}

// TestMissedText names the merge that had left out each red part.
func TestMissedText(t *testing.T) {
	awsOnly := plan{Code: true, Tests: []string{"providers/aws/s3"}, Legs: []string{"aws", "other"}, Compat: true, Clouds: []string{aws}, Raced: []string{"providers/aws/s3"}, Race: true}
	merges := []merge{
		{commit: "aaaaaaaaaaaa", subject: "fix(aws-s3): x (#1)", plan: awsOnly},
		{commit: "bbbbbbbbbbbb", subject: "ci: y (#2)", plan: all("ci.yml")},
		{commit: "cccccccccccc", subject: "docs: z (#3)", plan: plan{Tests: documentReaders()}},
	}

	for name, tc := range map[string]struct {
		red  red
		want map[string]bool // the merge named for it
	}{
		"package":     {red{"Test (1/6)", []string{"server/gcp/gcs"}}, map[string]bool{"(#1)": true, "(#3)": true}},
		"own-package": {red{"Test (1/6)", []string{"providers/aws/s3"}}, map[string]bool{"(#3)": true}},
		"leg":         {red{"Real-user image (gcp)", nil}, map[string]bool{"(#1)": true, "(#2)": true, "(#3)": true}},
		"own-leg":     {red{"Real-user (aws)", nil}, map[string]bool{"(#3)": true}},
		"terraform":   {red{"Terraform (azure-2)", nil}, map[string]bool{"(#1)": true, "(#2)": true, "(#3)": true}},
		"contrib":     {red{"Contrib (server)", nil}, map[string]bool{"(#1)": true, "(#3)": true}},
		"race-cloud":  {red{"Race (1/4)", []string{"providers/gcp/gcs"}}, map[string]bool{"(#1)": true, "(#3)": true}},
		"race-shared": {red{"Race (1/4)", []string{"internal/memstore"}}, map[string]bool{"(#1)": true, "(#3)": true}},
		"compile":     {red{"Contrib compile", nil}, map[string]bool{"(#1)": true, "(#3)": true}},
		"race-own":    {red{"Race (1/4)", []string{"providers/aws/s3"}}, map[string]bool{"(#3)": true}},
		"release":     {red{"Release builds (linux/amd64)", nil}, map[string]bool{"(#1)": true, "(#3)": true}},
		"every-pr":    {red{"Tidy", nil}, map[string]bool{"(#3)": true}},
	} {
		t.Run(name, func(t *testing.T) {
			got := missedText([]red{tc.red}, merges)

			for _, m := range merges {
				pr := m.subject[strings.LastIndex(m.subject, "("):]
				if strings.Contains(got, pr) != tc.want[pr] {
					t.Errorf("report %q, names %s: want %v", got, pr, tc.want[pr])
				}
			}
		})
	}

	if got := missedText([]red{{name: "Test (1/6)"}}, merges); !strings.Contains(got, "can't be told") || strings.Contains(got, "(#") {
		t.Errorf("a shard without a package gives %q", got)
	}

	// A change of only text had left out the jobs of the code.
	text := []merge{{commit: "dddddddddddd", subject: "docs: t (#4)", plan: plan{Code: true, Text: true, Tests: []string{guards}}}}
	for name, want := range map[string]bool{"Lint": true, "Compat matrix": true, "Build": true, "Tidy": false} {
		if got := missedText([]red{{name: name}}, text); strings.Contains(got, "(#4)") != want {
			t.Errorf("a red %s after a change of only text gives %q, naming it: want %v", name, got, want)
		}
	}

	// A change of one service had left out what is not its own.
	one := plan{Code: true, Small: []string{"aws/s3"}, Tests: []string{"providers/aws/s3"}, Raced: []string{"providers/aws/s3"}, Clouds: []string{aws},
		Legs: []string{"aws"}, SkipRows: "x"}
	small := []merge{{commit: "eeeeeeeeeeee", subject: "fix(aws-s3): w (#5)", plan: one}}

	for r, want := range map[string]bool{
		"Release builds (linux/amd64)": true, "Compat matrix": true, "Real-user (aws)": true, "Real-user image (aws)": true, "Terraform (aws-serve-1)": true,
		"Race (1/4) internal/memstore": true, "Race (1/4) providers/aws/s3": false, "Test (1/8) providers/aws/s3": false, "Lint": false, "Checks": false,
	} {
		name, pkg, _ := strings.Cut(r, ") ")
		job := red{name: name}

		if pkg != "" {
			job = red{name + ")", []string{pkg}}
		}

		if got := missedText([]red{job}, small); strings.Contains(got, "(#5)") != want {
			t.Errorf("a red %s after a change of one service gives %q, naming it: want %v", r, got, want)
		}
	}

	got := missedText([]red{{name: "Lint"}}, merges[:2])
	if !strings.Contains(got, "left out by no merge since the last green run: Lint") {
		t.Errorf("a red job nobody left out gives %q", got)
	}
}

// TestLastFull: a green run of development after a small change left tests out, so
// the merges are counted from the last one that ran everything.
func TestLastFull(t *testing.T) {
	at := func(id int64, event, sha string, jobs []ciJob) fakeRun {
		r := knownRun(id, event, development, jobs)
		r.SHA = sha

		return r
	}
	small := set(fullRun(), "Real-user (gcp)", skipped)

	for name, tc := range map[string]struct {
		runs []fakeRun
		want string
	}{
		"after-small": {[]fakeRun{at(9, pushEvent, "c", small), at(8, nightEvent, "b", fullRun()), at(7, pushEvent, "a", fullRun())}, "b"},
		"push":        {[]fakeRun{at(9, pushEvent, "c", fullRun()), at(8, nightEvent, "b", fullRun())}, "c"},
		"none":        {[]fakeRun{at(9, pushEvent, "c", small)}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			polls := 0

			got, err := lastFull(t.Context(), answers(t, tc.runs, "", &polls))
			if err != nil || got != tc.want {
				t.Fatalf("last full run on %q (%v), want %q", got, err, tc.want)
			}
		})
	}

	if _, err := lastFull(t.Context(), func(context.Context, string) ([]byte, error) { return nil, errors.New("down") }); err == nil {
		t.Error("no answer of the API gives no error")
	}
}
