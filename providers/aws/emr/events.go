package emr

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// The EventBridge events EMR publishes on its own
// (https://docs.aws.amazon.com/emr/latest/ManagementGuide/emr-manage-cloudwatch-events.html).
// The documentation lists no event for the BOOTSTRAPPING and TERMINATING states.
const (
	eventSource       = "aws.emr"
	eventClusterState = "EMR Cluster State Change"
	eventStepStatus   = "EMR Step Status Change"

	severityInfo = "INFO"
	severityWarn = "WARN"

	eventTimeLayout = "2006-01-02 15:04 UTC"
)

type clusterStateDetail struct {
	Severity          string `json:"severity"`
	StateChangeReason string `json:"stateChangeReason"`
	Name              string `json:"name"`
	ClusterID         string `json:"clusterId"`
	State             string `json:"state"`
	Message           string `json:"message"`
}

type stepStatusDetail struct {
	Severity        string `json:"severity"`
	ActionOnFailure string `json:"actionOnFailure"`
	StepID          string `json:"stepId"`
	Name            string `json:"name"`
	ClusterID       string `json:"clusterId"`
	State           string `json:"state"`
	Message         string `json:"message"`
}

// SetEventPublisher wires the event bus cluster and step state changes are
// published to.
func (s *Mock) SetEventPublisher(p awsevents.Publisher) {
	s.events.SetPublisher(p)
}

// publish sends one event once the current operation has released the mutex.
func (s *Mock) publish(ctx context.Context, detailType string, detail any) {
	lifecycle.Defer(ctx, func(ctx context.Context) {
		s.events.Emit(ctx, eventSource, detailType, detail)
	})
}

// enqueueClusterEvent records the event of the state c just entered.
func (s *Mock) enqueueClusterEvent(ctx context.Context, c *driver.Cluster, at time.Time) {
	message := clusterEventMessage(c, at.Format(eventTimeLayout))
	if message == "" {
		return
	}

	s.publish(ctx, eventClusterState, clusterStateDetail{
		Severity:          severityInfo,
		StateChangeReason: stateChangeReason(c),
		Name:              c.Name,
		ClusterID:         c.ID,
		State:             c.State,
		Message:           message,
	})
}

func clusterEventMessage(c *driver.Cluster, at string) string {
	subject := fmt.Sprintf("Amazon EMR cluster %s (%s)", c.ID, c.Name)

	switch c.State {
	case stateStarting:
		return fmt.Sprintf("%s was requested at %s and is being created.", subject, at)
	case stateRunning:
		return fmt.Sprintf("%s began running steps at %s.", subject, at)
	case stateWaiting:
		if c.StateChangeMessage == messageReady {
			return fmt.Sprintf("%s was created at %s and is ready for use.", subject, c.Creation.Format(eventTimeLayout))
		}

		return fmt.Sprintf("%s finished running all pending steps at %s.", subject, at)
	case stateTerminated:
		return fmt.Sprintf("Amazon EMR Cluster %s (%s) has terminated at %s with a reason of %s.",
			c.ID, c.Name, at, c.StateChangeCode)
	default:
		return ""
	}
}

// stateChangeReason renders the reason the way the event carries it: a JSON
// document inside a string, with the message only when a code is set.
func stateChangeReason(c *driver.Cluster) string {
	reason := struct {
		Code    string `json:"code"`
		Message string `json:"message,omitempty"`
	}{Code: c.StateChangeCode}

	if c.StateChangeCode != "" {
		reason.Message = c.StateChangeMessage
	}

	out, err := json.Marshal(reason)
	if err != nil {
		return "{}"
	}

	return string(out)
}

// enqueueStepEvent records the event of the state st just entered.
func (s *Mock) enqueueStepEvent(ctx context.Context, c *driver.Cluster, st *driver.Step, at time.Time) {
	severity := severityInfo
	if st.State == stepCancelPending || st.State == stepCancelled {
		severity = severityWarn
	}

	s.publish(ctx, eventStepStatus, stepStatusDetail{
		Severity:        severity,
		ActionOnFailure: st.ActionOnFailure,
		StepID:          st.ID,
		Name:            st.Name,
		ClusterID:       c.ID,
		State:           st.State,
		Message:         stepEventMessage(c, st, at.Format(eventTimeLayout)),
	})
}

func stepEventMessage(c *driver.Cluster, st *driver.Step, at string) string {
	stepName := fmt.Sprintf("%s (%s)", st.ID, st.Name)
	clusterName := fmt.Sprintf("Amazon EMR cluster %s (%s)", c.ID, c.Name)

	switch st.State {
	case stepPending:
		return fmt.Sprintf("Step %s was added to %s at %s and is pending execution.", stepName, clusterName, at)
	case stepRunning:
		return fmt.Sprintf("Step %s in %s started running at %s.", stepName, clusterName, at)
	case stepCancelPending:
		return fmt.Sprintf("Step %s in %s was cancelled at %s and is pending cancellation.", //nolint:misspell // EMR's text
			stepName, clusterName, at)
	case stepCancelled:
		return fmt.Sprintf("Cancellation request has succeeded for cluster step %s in %s at %s, "+
			"and the step is now cancelled.", stepName, clusterName, at) //nolint:misspell // EMR's text
	default:
		return completedStepMessage(st, stepName, clusterName, at)
	}
}

func completedStepMessage(st *driver.Step, stepName, clusterName, at string) string {
	if st.Started == nil || st.Ended == nil {
		return fmt.Sprintf("Step %s in %s completed execution at %s.", stepName, clusterName, at)
	}

	return fmt.Sprintf("Step %s in %s completed execution at %s. The step started running at %s and took %d minutes to complete.",
		stepName, clusterName, at, st.Started.Format(eventTimeLayout), int(st.Ended.Sub(*st.Started).Minutes()))
}
