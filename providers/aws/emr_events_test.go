package aws_test

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws"
	emrdriver "github.com/stackshy/cloudemu/v2/services/emr/driver"
)

type emrEventDetail struct {
	Severity          string `json:"severity"`
	StateChangeReason string `json:"stateChangeReason"`
	Name              string `json:"name"`
	ClusterID         string `json:"clusterId"`
	StepID            string `json:"stepId"`
	State             string `json:"state"`
	Message           string `json:"message"`
}

func emrPtr[T any](v T) *T { return &v }

// emrEvents runs a transient one-step cluster to its end and returns the
// delivered events in order.
func emrEvents(t *testing.T, opts ...config.Option) (string, []lifecycleEvent) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC))
	p := aws.New(append(opts, config.WithClock(clock))...)
	drain := captureEvents(t, p, `{"source":["aws.emr"]}`)

	c, err := p.EMR.RunJobFlow(t.Context(), &emrdriver.RunJobFlowInput{
		Name: emrPtr("etl"), Instances: &emrdriver.JobFlowInstancesConfig{},
		Steps: []emrdriver.StepConfig{{Name: emrPtr("job"), ActionOnFailure: "CONTINUE"}},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	clock.Advance(2 * time.Minute)
	p.EMR.Tick(t.Context(), clock.Now())

	return c.ID, drain()
}

func TestEMRPublishesStateChangeEvents(t *testing.T) {
	for name, opts := range map[string][]config.Option{"default": nil, "async": {config.WithAsyncSettle()}} {
		t.Run(name, func(t *testing.T) {
			id, events := emrEvents(t, opts...)

			var got []string

			for _, e := range events {
				var d emrEventDetail
				if err := json.Unmarshal(e.Detail, &d); err != nil {
					t.Fatal(err)
				}

				if e.Source != "aws.emr" || d.ClusterID != id || d.Severity != "INFO" || d.Message == "" || len(e.Resources) != 0 {
					t.Errorf("event %+v detail %+v", e, d)
				}

				got = append(got, e.DetailType+" "+d.State)

				if d.State == "TERMINATED" && d.StateChangeReason != `{"code":"ALL_STEPS_COMPLETED","message":"Steps completed"}` {
					t.Errorf("reason = %s", d.StateChangeReason)
				}

				if d.State == "STARTING" &&
					d.Message != "Amazon EMR cluster "+id+" (etl) was requested at 2026-01-02 03:04 UTC and is being created." {
					t.Errorf("message = %s", d.Message)
				}
			}

			want := []string{
				"EMR Cluster State Change STARTING",
				"EMR Step Status Change PENDING",
				"EMR Cluster State Change RUNNING",
				"EMR Step Status Change RUNNING",
				"EMR Step Status Change COMPLETED",
				"EMR Cluster State Change TERMINATED",
			}
			if !slices.Equal(got, want) {
				t.Errorf("events:\n got %q\nwant %q", got, want)
			}
		})
	}
}

func TestEMRCanceledStepEvents(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC))
	p := aws.New(config.WithClock(clock), config.WithAsyncSettle())
	drain := captureEvents(t, p, `{"source":["aws.emr"],"detail":{"severity":["WARN"]}}`)

	c, err := p.EMR.RunJobFlow(t.Context(), &emrdriver.RunJobFlowInput{
		Name: emrPtr("etl"), Instances: &emrdriver.JobFlowInstancesConfig{KeepJobFlowAliveWhenNoSteps: emrPtr(true)},
		Steps: []emrdriver.StepConfig{{Name: emrPtr("job")}},
	})
	if err != nil {
		t.Fatal(err)
	}

	clock.Advance(2 * time.Second)

	steps, err := p.EMR.ListSteps(t.Context(), c.ID, emrdriver.StepFilter{})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.EMR.CancelSteps(t.Context(), c.ID, []string{steps[0].ID}); err != nil {
		t.Fatal(err)
	}

	clock.Advance(time.Second)
	p.EMR.Tick(t.Context(), clock.Now())

	var states []string

	for _, e := range drain() {
		var d emrEventDetail
		if err := json.Unmarshal(e.Detail, &d); err != nil {
			t.Fatal(err)
		}

		states = append(states, d.State)
	}

	if !slices.Equal(states, []string{"CANCEL_PENDING", "CANCELLED"}) {
		t.Errorf("states = %v", states)
	}
}
