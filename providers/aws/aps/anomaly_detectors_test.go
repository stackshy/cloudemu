package aps_test

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

func detectorInput(workspaceID string) *driver.CreateAnomalyDetectorInput {
	return &driver.CreateAnomalyDetectorInput{
		AnomalyDetectorSettings: driver.AnomalyDetectorSettings{
			Configuration: &driver.RandomCutForest{Query: "avg(rate(http_requests_total[5m]))"},
		},
		WorkspaceID: workspaceID,
		Alias:       "latency",
		Tags:        map[string]string{"team": "obs"},
	}
}

func TestAnomalyDetectorLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "ad").WorkspaceID

	in := detectorInput(id)
	in.ClientToken = "tok"

	d, err := m.CreateAnomalyDetector(ctx, in)
	requireNoError(t, err)

	if !strings.HasPrefix(d.DetectorID, "ad-") || !strings.HasSuffix(d.Arn, ":anomalydetector/"+id+"/"+d.DetectorID) ||
		d.EvaluationIntervalInSeconds != 60 || *d.Configuration.ShingleSize != 8 || *d.Configuration.SampleSize != 256 {
		t.Fatalf("created detector = %+v", d)
	}

	replay, err := m.CreateAnomalyDetector(ctx, in)
	requireNoError(t, err)

	if replay.DetectorID != d.DetectorID {
		t.Fatal("a retry created a second detector")
	}

	other := detectorInput(id)
	other.Alias = "errors"
	_, err = m.CreateAnomalyDetector(ctx, other)
	requireNoError(t, err)

	list, _, err := m.ListAnomalyDetectors(ctx, id, "latency", driver.Page{})
	requireNoError(t, err)

	if len(list) != 1 || list[0].DetectorID != d.DetectorID {
		t.Fatalf("list by alias = %+v", list)
	}

	page, next, err := m.ListAnomalyDetectors(ctx, id, "", driver.Page{MaxResults: 1})
	requireNoError(t, err)

	if len(page) != 1 || next == "" {
		t.Fatalf("first page = %d detectors, token %q", len(page), next)
	}

	put := &driver.PutAnomalyDetectorInput{
		AnomalyDetectorSettings: driver.AnomalyDetectorSettings{
			EvaluationIntervalInSeconds: ptr(int32(300)),
			MissingDataAction:           &driver.MissingDataAction{Skip: ptr(true)},
			Labels:                      map[string]string{"env": "prod"},
			Configuration: &driver.RandomCutForest{
				Query: "SUM by (job) (up)", ShingleSize: ptr(int32(4)), IgnoreNearExpectedFromAbove: &driver.IgnoreNearExpected{Ratio: ptr(0.1)},
			},
		},
		WorkspaceID: id, DetectorID: d.DetectorID,
	}
	_, err = m.PutAnomalyDetector(ctx, put)
	requireNoError(t, err)

	got, err := m.DescribeAnomalyDetector(ctx, id, d.DetectorID)
	requireNoError(t, err)

	if got.Alias != "latency" || got.Tags["team"] != "obs" || got.EvaluationIntervalInSeconds != 300 ||
		*got.Configuration.ShingleSize != 4 || *got.Configuration.IgnoreNearExpectedFromAbove.Ratio != 0.1 ||
		!*got.MissingDataAction.Skip || got.Labels["env"] != "prod" {
		t.Fatalf("after put = %+v", got)
	}

	requireNoError(t, m.TagResource(ctx, d.Arn, map[string]string{"x": "y"}))
	requireNoError(t, m.UntagResource(ctx, d.Arn, []string{"team"}))

	tags, err := m.ListTagsForResource(ctx, d.Arn)
	requireNoError(t, err)

	if len(tags) != 1 || tags["x"] != "y" {
		t.Fatalf("tags = %v", tags)
	}

	requireNoError(t, m.DeleteAnomalyDetector(ctx, id, d.DetectorID))
	assertException(t, m.DeleteAnomalyDetector(ctx, id, d.DetectorID), driver.ExResourceNotFound)
	_, err = m.DescribeAnomalyDetector(ctx, id, d.DetectorID)
	assertException(t, err, driver.ExResourceNotFound)
	_, err = m.PutAnomalyDetector(ctx, put)
	assertException(t, err, driver.ExResourceNotFound)
	_, err = m.ListTagsForResource(ctx, d.Arn)
	assertException(t, err, driver.ExResourceNotFound)
}

func TestAnomalyDetectorValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	id := createWorkspace(t, m, "ad").WorkspaceID

	for name, change := range map[string]func(*driver.CreateAnomalyDetectorInput){
		"no alias":         func(in *driver.CreateAnomalyDetectorInput) { in.Alias = "" },
		"long alias":       func(in *driver.CreateAnomalyDetectorInput) { in.Alias = strings.Repeat("a", 65) },
		"no configuration": func(in *driver.CreateAnomalyDetectorInput) { in.Configuration = nil },
		"no query":         func(in *driver.CreateAnomalyDetectorInput) { in.Configuration.Query = "" },
		"no aggregation":   func(in *driver.CreateAnomalyDetectorInput) { in.Configuration.Query = "rate(up[5m])" },
		"short interval":   func(in *driver.CreateAnomalyDetectorInput) { in.EvaluationIntervalInSeconds = ptr(int32(29)) },
		"shingle size":     func(in *driver.CreateAnomalyDetectorInput) { in.Configuration.ShingleSize = ptr(int32(1)) },
		"sample size":      func(in *driver.CreateAnomalyDetectorInput) { in.Configuration.SampleSize = ptr(int32(1025)) },
		"both actions": func(in *driver.CreateAnomalyDetectorInput) {
			in.MissingDataAction = &driver.MissingDataAction{Skip: ptr(true), MarkAsAnomaly: ptr(true)}
		},
		"empty ignore": func(in *driver.CreateAnomalyDetectorInput) {
			in.Configuration.IgnoreNearExpectedFromBelow = &driver.IgnoreNearExpected{}
		},
		"nan ratio": func(in *driver.CreateAnomalyDetectorInput) {
			in.Configuration.IgnoreNearExpectedFromAbove = &driver.IgnoreNearExpected{Ratio: ptr(math.NaN())}
		},
		"reserved label": func(in *driver.CreateAnomalyDetectorInput) { in.Labels = map[string]string{"__a": "b"} },
		"empty label":    func(in *driver.CreateAnomalyDetectorInput) { in.Labels = map[string]string{"a": ""} },
	} {
		t.Run(name, func(t *testing.T) {
			in := detectorInput(id)
			change(in)

			_, err := m.CreateAnomalyDetector(ctx, in)
			assertException(t, err, driver.ExValidation)
		})
	}

	_, err := m.CreateAnomalyDetector(ctx, detectorInput("ws-missing"))
	assertException(t, err, driver.ExResourceNotFound)
}
