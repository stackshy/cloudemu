package aws_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/providers/aws/ec2"
	smmock "github.com/stackshy/cloudemu/v2/providers/aws/sagemaker"
	"github.com/stackshy/cloudemu/v2/providers/aws/ssm"
	cadriver "github.com/stackshy/cloudemu/v2/services/codeartifact/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	ecsdriver "github.com/stackshy/cloudemu/v2/services/ecs/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	gluedriver "github.com/stackshy/cloudemu/v2/services/glue/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	psdriver "github.com/stackshy/cloudemu/v2/services/parameterstore/driver"
	smdriver "github.com/stackshy/cloudemu/v2/services/sagemaker/driver"
	sfndriver "github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// testAccountID is the default account of a provider built with no options.
const testAccountID = "123456789012"

// lifecycleEvent is the EventBridge envelope a rule target receives.
type lifecycleEvent struct {
	Version    string          `json:"version"`
	ID         string          `json:"id"`
	DetailType string          `json:"detail-type"`
	Source     string          `json:"source"`
	Account    string          `json:"account"`
	Region     string          `json:"region"`
	Resources  []string        `json:"resources"`
	Detail     json.RawMessage `json:"detail"`
}

// captureEvents creates an SQS queue and a default-bus rule matching the given
// event pattern that targets it, returning a func draining the delivered
// events. This is exactly how a real user reacts to native AWS events.
func captureEvents(t *testing.T, p *aws.Provider, pattern string) func() []lifecycleEvent {
	t.Helper()

	ctx := context.Background()

	q, err := p.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "lifecycle-events"})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	if _, err := p.EventBridge.PutRule(ctx, &ebdriver.RuleConfig{Name: "native", EventPattern: pattern}); err != nil {
		t.Fatalf("PutRule: %v", err)
	}

	if err := p.EventBridge.PutTargets(ctx, "", "native", []ebdriver.Target{{ID: "q", ARN: q.ARN}}); err != nil {
		t.Fatalf("PutTargets: %v", err)
	}

	return func() []lifecycleEvent {
		t.Helper()

		var out []lifecycleEvent

		for {
			msgs, err := p.SQS.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 10})
			if err != nil {
				t.Fatalf("ReceiveMessages: %v", err)
			}

			if len(msgs) == 0 {
				return out
			}

			for _, msg := range msgs {
				var ev lifecycleEvent
				if err := json.Unmarshal([]byte(msg.Body), &ev); err != nil {
					t.Fatalf("event body is not JSON: %v: %s", err, msg.Body)
				}

				out = append(out, ev)

				if err := p.SQS.DeleteMessage(ctx, q.URL, msg.ReceiptHandle); err != nil {
					t.Fatalf("DeleteMessage: %v", err)
				}
			}
		}
	}
}

// detailOf decodes an event's detail into a generic map.
func detailOf(t *testing.T, ev *lifecycleEvent) map[string]any {
	t.Helper()

	var d map[string]any
	if err := json.Unmarshal(ev.Detail, &d); err != nil {
		t.Fatalf("detail is not a JSON object: %v", err)
	}

	return d
}

// requireEnvelope asserts the event carries the real envelope identity.
func requireEnvelope(t *testing.T, ev *lifecycleEvent, source, detailType string) {
	t.Helper()

	if ev.Source != source || ev.DetailType != detailType {
		t.Fatalf("event = %s / %s, want %s / %s", ev.Source, ev.DetailType, source, detailType)
	}

	if ev.Version != "0" || ev.ID == "" || ev.Account != testAccountID || ev.Region != config.DefaultRegion {
		t.Fatalf("bad envelope: %+v", ev)
	}
}

func TestEC2InstanceStateChangeEvents(t *testing.T) {
	p := aws.New()
	ctx := context.Background()
	drain := captureEvents(t, p,
		`{"source":["aws.ec2"],"detail-type":["EC2 Instance State-change Notification"]}`)

	insts, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "ami-12345678", InstanceType: "t3.micro"}, 1)
	if err != nil {
		t.Fatalf("RunInstances: %v", err)
	}

	id := insts[0].ID

	if err := p.EC2.StopInstances(ctx, []string{id}); err != nil {
		t.Fatalf("StopInstances: %v", err)
	}

	if err := p.EC2.StartInstances(ctx, []string{id}); err != nil {
		t.Fatalf("StartInstances: %v", err)
	}

	// Reboot keeps the instance running: real EC2 emits no state change for it.
	if err := p.EC2.RebootInstances(ctx, []string{id}); err != nil {
		t.Fatalf("RebootInstances: %v", err)
	}

	if err := p.EC2.TerminateInstances(ctx, []string{id}); err != nil {
		t.Fatalf("TerminateInstances: %v", err)
	}

	events := drain()
	want := []string{"pending", "running", "stopping", "stopped", "pending", "running", "shutting-down", "terminated"}

	if len(events) != len(want) {
		t.Fatalf("got %d events, want %d (%v)", len(events), len(want), want)
	}

	arn := "arn:aws:ec2:" + config.DefaultRegion + ":" + testAccountID + ":instance/" + id

	for i := range events {
		requireEnvelope(t, &events[i], "aws.ec2", "EC2 Instance State-change Notification")

		d := detailOf(t, &events[i])
		if d["instance-id"] != id || d["state"] != want[i] {
			t.Fatalf("event %d detail = %v, want instance-id=%s state=%s", i, d, id, want[i])
		}

		if len(events[i].Resources) != 1 || events[i].Resources[0] != arn {
			t.Fatalf("event %d resources = %v, want [%s]", i, events[i].Resources, arn)
		}
	}
}

func TestECSTaskAndServiceEvents(t *testing.T) {
	p := aws.New()
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.ecs"]}`)

	if _, err := p.ECS.CreateCluster(ctx, ecsdriver.CreateClusterInput{Name: "prod"}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := p.ECS.RegisterTaskDefinition(ctx, ecsdriver.RegisterTaskDefinitionInput{
		Family: "web", ContainerDefinitions: []ecsdriver.ContainerDefinition{{Name: "c", Image: "nginx"}},
	}); err != nil {
		t.Fatalf("RegisterTaskDefinition: %v", err)
	}

	tasks, _, err := p.ECS.RunTask(ctx, ecsdriver.RunTaskInput{Cluster: "prod", TaskDefinition: "web", LaunchType: "EXTERNAL"})
	if err != nil || len(tasks) != 1 {
		t.Fatalf("RunTask: %v (%d tasks)", err, len(tasks))
	}

	if _, err := p.ECS.StopTask(ctx, "prod", tasks[0].ARN, "done"); err != nil {
		t.Fatalf("StopTask: %v", err)
	}

	svc, err := p.ECS.CreateService(ctx, ecsdriver.CreateServiceInput{
		ServiceName: "api", Cluster: "prod", TaskDefinition: "web", DesiredCount: 0,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	events := drain()

	var taskEvents, deployments, actions []lifecycleEvent

	for i := range events {
		switch events[i].DetailType {
		case "ECS Task State Change":
			taskEvents = append(taskEvents, events[i])
		case "ECS Deployment State Change":
			deployments = append(deployments, events[i])
		case "ECS Service Action":
			actions = append(actions, events[i])
		default:
			t.Fatalf("unexpected event %q", events[i].DetailType)
		}
	}

	// An EXTERNAL task has no ENI: it passes PENDING, ACTIVATING, RUNNING on launch
	// and DEACTIVATING, STOPPING, STOPPED on stop, one event (version +1) each.
	wantStates := []string{"PENDING", "ACTIVATING", "RUNNING", "DEACTIVATING", "STOPPING", "STOPPED"}
	if len(taskEvents) != len(wantStates) {
		t.Fatalf("got %d task events, want %d", len(taskEvents), len(wantStates))
	}

	for i, want := range wantStates {
		requireEnvelope(t, &taskEvents[i], "aws.ecs", "ECS Task State Change")

		d := detailOf(t, &taskEvents[i])
		if d["taskArn"] != tasks[0].ARN || d["lastStatus"] != want || d["clusterArn"] != tasks[0].ClusterARN {
			t.Fatalf("task event %d detail = %v, want lastStatus %s", i, d, want)
		}

		if d["version"] != float64(i+1) {
			t.Fatalf("task event %d version = %v, want %d", i, d["version"], i+1)
		}

		if taskEvents[i].Resources[0] != tasks[0].ARN {
			t.Fatalf("task event resources = %v", taskEvents[i].Resources)
		}
	}

	const running, stopped = 2, 5

	if d := detailOf(t, &taskEvents[stopped]); d["stoppedReason"] != "done" || d["desiredStatus"] != "STOPPED" {
		t.Fatalf("STOPPED detail = %v", d)
	}

	requireTaskTimeline(t, detailOf(t, &taskEvents[running]), detailOf(t, &taskEvents[stopped]))

	if len(deployments) != 2 {
		t.Fatalf("got %d deployment events, want in-progress and completed", len(deployments))
	}

	for i, want := range []string{"SERVICE_DEPLOYMENT_IN_PROGRESS", "SERVICE_DEPLOYMENT_COMPLETED"} {
		requireEnvelope(t, &deployments[i], "aws.ecs", "ECS Deployment State Change")

		if d := detailOf(t, &deployments[i]); d["eventName"] != want || d["eventType"] != "INFO" || d["deploymentId"] == nil {
			t.Fatalf("deployment event %d detail = %v, want %s", i, d, want)
		}

		if deployments[i].Resources[0] != svc.ARN {
			t.Fatalf("deployment event resources = %v, want [%s]", deployments[i].Resources, svc.ARN)
		}
	}

	var steady bool

	for i := range actions {
		requireEnvelope(t, &actions[i], "aws.ecs", "ECS Service Action")

		if d := detailOf(t, &actions[i]); d["eventName"] == "SERVICE_STEADY_STATE" && d["eventType"] == "INFO" {
			steady = true
		}

		if actions[i].Resources[0] != svc.ARN {
			t.Fatalf("service action resources = %v, want [%s]", actions[i].Resources, svc.ARN)
		}
	}

	if !steady {
		t.Fatal("no SERVICE_STEADY_STATE service action")
	}
}

// requireTaskTimeline asserts the computed task fields of the launch and stop
// events: startedAt/connectivity/availabilityZone on RUNNING, stoppingAt and
// stoppedAt on STOPPED, and the container identity plus a STOPPED-only
// exitCode on containers[].
func requireTaskTimeline(t *testing.T, running, stopped map[string]any) {
	t.Helper()

	if running["startedAt"] == nil || running["connectivity"] != "CONNECTED" || running["availabilityZone"] != "us-east-1a" ||
		running["stoppedAt"] != nil {
		t.Fatalf("RUNNING timeline = %v", running)
	}

	if stopped["stoppingAt"] == nil || stopped["stoppedAt"] == nil || stopped["startedAt"] != running["startedAt"] {
		t.Fatalf("STOPPED timeline = %v", stopped)
	}

	rc := running["containers"].([]any)[0].(map[string]any)
	sc := stopped["containers"].([]any)[0].(map[string]any)

	arn, _ := rc["containerArn"].(string)
	if arn == "" || sc["containerArn"] != arn || rc["name"] != "c" || rc["lastStatus"] != "RUNNING" {
		t.Fatalf("RUNNING container = %v", rc)
	}

	if _, has := rc["exitCode"]; has {
		t.Fatalf("RUNNING container reports exitCode: %v", rc)
	}

	if sc["lastStatus"] != "STOPPED" || sc["exitCode"] == nil {
		t.Fatalf("STOPPED container = %v", sc)
	}
}

// TestECSDeregisterInstanceStopsTasksWithEvents pins that force-deregistering a
// container instance publishes a STOPPED event for each task it stops.
func TestECSDeregisterInstanceStopsTasksWithEvents(t *testing.T) {
	p := aws.New()
	ctx := context.Background()

	if _, err := p.ECS.CreateCluster(ctx, ecsdriver.CreateClusterInput{Name: "prod"}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := p.ECS.RegisterTaskDefinition(ctx, ecsdriver.RegisterTaskDefinitionInput{
		Family: "web", ContainerDefinitions: []ecsdriver.ContainerDefinition{{Name: "c", Image: "nginx"}},
	}); err != nil {
		t.Fatalf("RegisterTaskDefinition: %v", err)
	}

	ci := p.ECS.SeedContainerInstance("prod", "i-deregister")

	tasks, _, err := p.ECS.RunTask(ctx, ecsdriver.RunTaskInput{Cluster: "prod", TaskDefinition: "web", Count: 2})
	if err != nil || len(tasks) != 2 {
		t.Fatalf("RunTask: %v (%d tasks)", err, len(tasks))
	}

	drain := captureEvents(t, p, `{"source":["aws.ecs"],"detail":{"lastStatus":["STOPPED"]}}`)

	if _, err := p.ECS.DeregisterContainerInstance(ctx, "prod", ci.ARN, true); err != nil {
		t.Fatalf("DeregisterContainerInstance: %v", err)
	}

	events := drain()
	if len(events) != 2 {
		t.Fatalf("got %d STOPPED events, want 2", len(events))
	}

	for i := range events {
		d := detailOf(t, &events[i])
		if d["stopCode"] != "TerminationNotice" || d["containerInstanceArn"] != ci.ARN || d["stoppedAt"] == nil {
			t.Fatalf("deregister STOPPED detail = %v", d)
		}
	}
}

func TestStepFunctionsExecutionStatusChangeEvents(t *testing.T) {
	p := aws.New()
	ctx := context.Background()
	drain := captureEvents(t, p,
		`{"source":["aws.states"],"detail-type":["Step Functions Execution Status Change"]}`)

	smArn, _, _, err := p.SFN.CreateStateMachine(ctx, sfndriver.CreateStateMachineInput{
		Name:       "flow",
		Definition: `{"StartAt":"Done","States":{"Done":{"Type":"Pass","Result":{"ok":true},"End":true}}}`,
		RoleArn:    "arn:aws:iam::123456789012:role/sfn",
	})
	if err != nil {
		t.Fatalf("CreateStateMachine: %v", err)
	}

	exec, err := p.SFN.StartExecution(ctx, sfndriver.StartExecutionInput{StateMachineArn: smArn, Name: "run-1", Input: `{"a":1}`})
	if err != nil {
		t.Fatalf("StartExecution: %v", err)
	}

	events := drain()
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2 (RUNNING, SUCCEEDED)", len(events))
	}

	for i, want := range []string{"RUNNING", "SUCCEEDED"} {
		requireEnvelope(t, &events[i], "aws.states", "Step Functions Execution Status Change")

		d := detailOf(t, &events[i])
		if d["executionArn"] != exec.ARN || d["stateMachineArn"] != smArn || d["status"] != want || d["name"] != "run-1" {
			t.Fatalf("event %d detail = %v, want status %s", i, d, want)
		}

		if events[i].Resources[0] != exec.ARN {
			t.Fatalf("resources = %v", events[i].Resources)
		}
	}

	running, done := detailOf(t, &events[0]), detailOf(t, &events[1])
	if running["stopDate"] != nil || running["output"] != nil || done["output"] != `{"ok":true}` || done["stopDate"] == nil {
		t.Fatalf("RUNNING=%v SUCCEEDED=%v", running, done)
	}

	requireRedrive(t, running, 0, "NOT_REDRIVABLE", "Execution is RUNNING and cannot be redriven")
	requireRedrive(t, done, 0, "NOT_REDRIVABLE", "Execution is SUCCEEDED and cannot be redriven")

	// A SUCCEEDED execution is not redrivable: no new events are published.
	if _, err := p.SFN.RedriveExecution(ctx, exec.ARN); err == nil {
		t.Fatal("RedriveExecution of a SUCCEEDED execution succeeded, want ExecutionNotRedrivable")
	}

	if extra := drain(); len(extra) != 0 {
		t.Fatalf("rejected redrive published %d events", len(extra))
	}
}

// TestStepFunctionsRedriveEvents pins the events of a redrive, starting (as a
// real redrive must) from a FAILED STANDARD execution: FAILED is REDRIVABLE,
// and the redriven run publishes RUNNING -> SUCCEEDED counted as redrive 1.
func TestStepFunctionsRedriveEvents(t *testing.T) {
	p := aws.New()
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.states"]}`)

	smArn, _, _, err := p.SFN.CreateStateMachine(ctx, sfndriver.CreateStateMachineInput{
		Name: "flaky",
		Definition: `{"StartAt":"Put","States":{"Put":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:putItem",
			"Parameters":{"TableName":"flaky","Item":{"pk":{"S":"a"}}},"End":true}}}`,
		RoleArn: "arn:aws:iam::123456789012:role/sfn",
	})
	if err != nil {
		t.Fatalf("CreateStateMachine: %v", err)
	}

	exec, err := p.SFN.StartExecution(ctx, sfndriver.StartExecutionInput{StateMachineArn: smArn, Name: "run-1"})
	if err != nil {
		t.Fatalf("StartExecution: %v", err)
	}

	first := drain()
	if len(first) != 2 {
		t.Fatalf("got %d events, want 2 (RUNNING, FAILED)", len(first))
	}

	// The table the Task writes does not exist yet, so the run fails; creating
	// it before the redrive lets the re-run of the failed state succeed.
	failed := detailOf(t, &first[1])
	if failed["status"] != "FAILED" || failed["error"] != "DynamoDB.ResourceNotFoundException" {
		t.Fatalf("FAILED event = %v", failed)
	}

	requireRedrive(t, failed, 0, "REDRIVABLE", nil)

	if err := p.DynamoDB.CreateTable(ctx, dbdriver.TableConfig{Name: "flaky", PartitionKey: "pk"}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	if _, err := p.SFN.RedriveExecution(ctx, exec.ARN); err != nil {
		t.Fatalf("RedriveExecution: %v", err)
	}

	redriven := drain()
	if len(redriven) != 2 {
		t.Fatalf("got %d events after redrive, want 2", len(redriven))
	}

	for i, want := range []string{"RUNNING", "SUCCEEDED"} {
		d := detailOf(t, &redriven[i])
		if d["status"] != want || d["redriveCount"] != float64(1) || d["redriveDate"] == nil || d["error"] != nil {
			t.Fatalf("redriven event %d = %v, want %s with redriveCount 1, a redriveDate, no error", i, d, want)
		}
	}
}

// requireRedrive asserts an execution event's redrive fields.
func requireRedrive(t *testing.T, d map[string]any, count float64, status string, reason any) {
	t.Helper()

	if d["redriveCount"] != count || d["redriveStatus"] != status || d["redriveStatusReason"] != reason {
		t.Fatalf("redrive fields = count %v status %v reason %v, want %v %v %v",
			d["redriveCount"], d["redriveStatus"], d["redriveStatusReason"], count, status, reason)
	}

	if _, present := d["redriveDate"]; !present || (count == 0 && d["redriveDate"] != nil) {
		t.Fatalf("redriveDate = %v (present %v)", d["redriveDate"], present)
	}
}

func TestECRImageActionEvents(t *testing.T) {
	p := aws.New()
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.ecr"],"detail-type":["ECR Image Action"]}`)

	if _, err := p.ECR.CreateRepository(ctx, crdriver.RepositoryConfig{Name: "app"}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	img, err := p.ECR.PutImage(ctx, &crdriver.ImageManifest{Repository: "app", Tag: "v1", Manifest: `{"schemaVersion":2}`})
	if err != nil {
		t.Fatalf("PutImage: %v", err)
	}

	if err := p.ECR.DeleteImage(ctx, "app", "v1"); err != nil {
		t.Fatalf("DeleteImage: %v", err)
	}

	events := drain()
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2 (PUSH, DELETE)", len(events))
	}

	for i, action := range []string{"PUSH", "DELETE"} {
		requireEnvelope(t, &events[i], "aws.ecr", "ECR Image Action")

		d := detailOf(t, &events[i])
		if d["action-type"] != action || d["result"] != "SUCCESS" || d["repository-name"] != "app" ||
			d["image-digest"] != img.Digest || d["image-tag"] != "v1" {
			t.Fatalf("event %d detail = %v, want action %s", i, d, action)
		}
	}
}

func TestSSMParameterStoreChangeEvents(t *testing.T) {
	p := aws.New()
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.ssm"],"detail-type":["Parameter Store Change"]}`)

	put := psdriver.PutConfig{Name: "/app/db", Value: "v1", Type: "String", Description: "db host"}
	if _, _, err := p.SSM.PutParameter(ctx, put); err != nil {
		t.Fatalf("PutParameter: %v", err)
	}

	put.Value, put.Overwrite = "v2", true
	if _, _, err := p.SSM.PutParameter(ctx, put); err != nil {
		t.Fatalf("PutParameter overwrite: %v", err)
	}

	if _, _, err := p.SSM.LabelParameterVersion(ctx, "/app/db", 2, []string{"prod"}); err != nil {
		t.Fatalf("LabelParameterVersion: %v", err)
	}

	if err := p.SSM.DeleteParameter(ctx, "/app/db"); err != nil {
		t.Fatalf("DeleteParameter: %v", err)
	}

	events := drain()
	want := []string{"Create", "Update", "LabelParameterVersion", "Delete"}

	if len(events) != len(want) {
		t.Fatalf("got %d events, want %d", len(events), len(want))
	}

	arn := "arn:aws:ssm:" + config.DefaultRegion + ":" + testAccountID + ":parameter/app/db"

	for i := range events {
		requireEnvelope(t, &events[i], "aws.ssm", "Parameter Store Change")

		d := detailOf(t, &events[i])
		if d["operation"] != want[i] || d["name"] != "/app/db" || d["type"] != "String" || d["description"] != "db host" {
			t.Fatalf("event %d detail = %v, want operation %s", i, d, want[i])
		}

		if len(events[i].Resources) != 1 || events[i].Resources[0] != arn {
			t.Fatalf("resources = %v, want [%s]", events[i].Resources, arn)
		}
	}
}

func TestSSMParameterPolicyActionEvents(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	p := aws.New(config.WithClock(clock))
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.ssm"],"detail-type":["Parameter Store Policy Action"]}`)

	pols := `[{"Type":"Expiration","Version":"1.0","Attributes":{"Timestamp":"2026-01-01T00:10:00Z"}}]`
	if _, _, err := p.SSM.PutParameter(ctx, psdriver.PutConfig{
		Name: "/app/ttl", Value: "v", Type: "SecureString", Tier: "Advanced", Policies: &pols,
	}); err != nil {
		t.Fatalf("PutParameter: %v", err)
	}

	if !p.SSM.Tick(context.Background(), clock.Now().Add(10*time.Minute)) {
		t.Fatal("Tick reported no change at the expiration time")
	}

	events := drain()
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}

	requireEnvelope(t, &events[0], "aws.ssm", "Parameter Store Policy Action")

	d := detailOf(t, &events[0])
	if d["parameter-name"] != "/app/ttl" || d["parameter-type"] != "SecureString" ||
		d["policy-type"] != "Expiration" || d["action-status"] != "Finished" {
		t.Fatalf("detail = %v", d)
	}

	arn := "arn:aws:ssm:" + config.DefaultRegion + ":" + testAccountID + ":parameter/app/ttl"
	if len(events[0].Resources) != 1 || events[0].Resources[0] != arn {
		t.Fatalf("resources = %v, want [%s]", events[0].Resources, arn)
	}

	if _, err := p.SSM.GetParameter(ctx, "/app/ttl", false); err == nil {
		t.Fatal("expired parameter still readable")
	}
}

// glueCrawlerSetup builds a provider on a fake clock with a crawler and a
// capture rule for Glue events.
func glueCrawlerSetup(t *testing.T) (*aws.Provider, *config.FakeClock, func() []lifecycleEvent) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	p := aws.New(config.WithClock(clock))
	drain := captureEvents(t, p, `{"source":["aws.glue"],"detail-type":["Glue Crawler State Change"]}`)

	if err := p.Glue.CreateCrawler(context.Background(), gluedriver.Crawler{
		Name: "crawl", Role: "arn:aws:iam::123456789012:role/glue", DatabaseName: "db",
		Targets: map[string]any{"S3Targets": []any{map[string]any{"Path": "s3://b/data"}}},
	}); err != nil {
		t.Fatalf("CreateCrawler: %v", err)
	}

	return p, clock, drain
}

// crawlerStates returns the detail.state of each crawler event.
func crawlerStates(t *testing.T, events []lifecycleEvent) []string {
	t.Helper()

	out := make([]string, 0, len(events))

	for i := range events {
		requireEnvelope(t, &events[i], "aws.glue", "Glue Crawler State Change")

		d := detailOf(t, &events[i])
		if d["crawlerName"] != "crawl" {
			t.Fatalf("crawler event detail = %v", d)
		}

		out = append(out, d["state"].(string))
	}

	return out
}

// TestGlueCrawlerSucceededOnlyAfterCancelWindow pins that a crawl publishes
// Started at once and Succeeded only once it can no longer be canceled.
func TestGlueCrawlerSucceededOnlyAfterCancelWindow(t *testing.T) {
	p, clock, drain := glueCrawlerSetup(t)
	ctx := context.Background()

	if err := p.Glue.StartCrawler(ctx, "crawl"); err != nil {
		t.Fatalf("StartCrawler: %v", err)
	}

	if got := crawlerStates(t, drain()); len(got) != 1 || got[0] != "Started" {
		t.Fatalf("events right after StartCrawler = %v, want [Started]", got)
	}

	clock.Advance(2 * time.Minute)

	if _, err := p.Glue.GetCrawler(ctx, "crawl"); err != nil {
		t.Fatalf("GetCrawler: %v", err)
	}

	events := drain()
	if got := crawlerStates(t, events); len(got) != 1 || got[0] != "Succeeded" {
		t.Fatalf("events after the window closed = %v, want [Succeeded]", got)
	}

	if d := detailOf(t, &events[0]); d["runningTime (sec)"] != "60" || d["completionDate"] == nil {
		t.Fatalf("Succeeded detail = %v", d)
	}

	// Published exactly once.
	if _, err := p.Glue.GetCrawler(ctx, "crawl"); err != nil {
		t.Fatalf("GetCrawler: %v", err)
	}

	if extra := drain(); len(extra) != 0 {
		t.Fatalf("Succeeded published again: %d events", len(extra))
	}
}

// TestGlueCrawlerStoppedPublishesNoSucceeded pins that a crawl canceled inside
// its window never publishes Succeeded: real Glue documents only Started,
// Succeeded and Failed crawler events, so a canceled crawl ends at Started.
func TestGlueCrawlerStoppedPublishesNoSucceeded(t *testing.T) {
	p, clock, drain := glueCrawlerSetup(t)
	ctx := context.Background()

	if err := p.Glue.StartCrawler(ctx, "crawl"); err != nil {
		t.Fatalf("StartCrawler: %v", err)
	}

	if err := p.Glue.StopCrawler(ctx, "crawl"); err != nil {
		t.Fatalf("StopCrawler: %v", err)
	}

	clock.Advance(2 * time.Minute)

	c, err := p.Glue.GetCrawler(ctx, "crawl")
	if err != nil || c.LastCrawlStatus != gluedriver.CrawlCancelled {
		t.Fatalf("GetCrawler = %+v (%v), want LastCrawlStatus CANCELLED", c, err)
	}

	if got := crawlerStates(t, drain()); len(got) != 1 || got[0] != "Started" {
		t.Fatalf("events for a canceled crawl = %v, want [Started] only", got)
	}
}

func TestGlueJobAndCrawlerStateChangeEvents(t *testing.T) {
	p := aws.New()
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.glue"]}`)

	role := "arn:aws:iam::123456789012:role/glue"

	if _, err := p.Glue.CreateJob(ctx, gluedriver.Job{
		Name: "etl", Role: role, Command: map[string]any{"Name": "glueetl", "ScriptLocation": "s3://b/s.py"},
	}); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	runID, err := p.Glue.StartJobRun(ctx, "etl", nil)
	if err != nil {
		t.Fatalf("StartJobRun: %v", err)
	}

	if err := p.Glue.CreateCrawler(ctx, gluedriver.Crawler{
		Name: "crawl", Role: role, DatabaseName: "db",
		Targets: map[string]any{"S3Targets": []any{map[string]any{"Path": "s3://b/data"}}},
	}); err != nil {
		t.Fatalf("CreateCrawler: %v", err)
	}

	if err := p.Glue.StartCrawler(ctx, "crawl"); err != nil {
		t.Fatalf("StartCrawler: %v", err)
	}

	// The crawl is still inside its cancel window: only Started so far.
	events := drain()
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2 (job SUCCEEDED, crawler Started)", len(events))
	}

	requireEnvelope(t, &events[0], "aws.glue", "Glue Job State Change")

	if d := detailOf(t, &events[0]); d["jobName"] != "etl" || d["jobRunId"] != runID ||
		d["state"] != "SUCCEEDED" || d["severity"] != "INFO" {
		t.Fatalf("job detail = %v", d)
	}

	requireEnvelope(t, &events[1], "aws.glue", "Glue Crawler State Change")

	if d := detailOf(t, &events[1]); d["crawlerName"] != "crawl" || d["state"] != "Started" {
		t.Fatalf("crawler event detail = %v, want state Started", d)
	}
}

// TestLifecycleEventsPatternMismatchNotDelivered pins that native events route
// through ordinary rule matching: a rule for a different source receives none.
func TestLifecycleEventsPatternMismatchNotDelivered(t *testing.T) {
	p := aws.New()
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.ecr"]}`)

	if _, _, err := p.SSM.PutParameter(ctx, psdriver.PutConfig{Name: "p", Value: "v", Type: "String"}); err != nil {
		t.Fatalf("PutParameter: %v", err)
	}

	if events := drain(); len(events) != 0 {
		t.Fatalf("got %d events for a non-matching rule, want 0", len(events))
	}
}

// passMachine is a one-state STANDARD workflow that succeeds immediately.
const passMachine = `{"StartAt":"Done","States":{"Done":{"Type":"Pass","End":true}}}`

// TestStepFunctionsExpressAndAbortEvents pins the two non-default paths: an
// EXPRESS workflow publishes no status-change events (real Step Functions
// emits them for STANDARD only), and aborting a still-running STANDARD
// execution publishes ABORTED.
func TestStepFunctionsExpressAndAbortEvents(t *testing.T) {
	p := aws.New(config.WithAsyncSettle())
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.states"]}`)

	expressArn, _, _, err := p.SFN.CreateStateMachine(ctx, sfndriver.CreateStateMachineInput{
		Name: "fast", Definition: passMachine, RoleArn: "arn:aws:iam::123456789012:role/sfn", Type: "EXPRESS",
	})
	if err != nil {
		t.Fatalf("CreateStateMachine EXPRESS: %v", err)
	}

	if _, err := p.SFN.StartExecution(ctx, sfndriver.StartExecutionInput{StateMachineArn: expressArn}); err != nil {
		t.Fatalf("StartExecution EXPRESS: %v", err)
	}

	if events := drain(); len(events) != 0 {
		t.Fatalf("EXPRESS execution published %d events, want 0", len(events))
	}

	stdArn, _, _, err := p.SFN.CreateStateMachine(ctx, sfndriver.CreateStateMachineInput{
		Name: "slow", Definition: passMachine, RoleArn: "arn:aws:iam::123456789012:role/sfn",
	})
	if err != nil {
		t.Fatalf("CreateStateMachine STANDARD: %v", err)
	}

	exec, err := p.SFN.StartExecution(ctx, sfndriver.StartExecutionInput{StateMachineArn: stdArn})
	if err != nil {
		t.Fatalf("StartExecution STANDARD: %v", err)
	}

	if _, err := p.SFN.StopExecution(ctx, exec.ARN, "Cancelled", "user"); err != nil {
		t.Fatalf("StopExecution: %v", err)
	}

	events := drain()
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2 (RUNNING, ABORTED)", len(events))
	}

	aborted := detailOf(t, &events[1])
	if detailOf(t, &events[0])["status"] != "RUNNING" || aborted["status"] != "ABORTED" ||
		aborted["error"] != "Cancelled" || aborted["cause"] != "user" {
		t.Fatalf("events = %v / %v", detailOf(t, &events[0]), aborted)
	}

	// An aborted STANDARD execution is redrivable, so no reason is given.
	requireRedrive(t, aborted, 0, "REDRIVABLE", nil)
}

// TestLifecycleEventLoopIsBounded pins the recursion guard on service events:
// a rule whose target re-triggers the event's producer (every RUNNING
// execution starts another) is synchronous in-process, so without the guard it
// would recurse until the goroutine stack overflows.
func TestLifecycleEventLoopIsBounded(t *testing.T) {
	p := aws.New()
	ctx := context.Background()

	smArn, _, _, err := p.SFN.CreateStateMachine(ctx, sfndriver.CreateStateMachineInput{
		Name: "loop", Definition: passMachine, RoleArn: "arn:aws:iam::123456789012:role/sfn",
	})
	if err != nil {
		t.Fatalf("CreateStateMachine: %v", err)
	}

	if _, err := p.EventBridge.PutRule(ctx, &ebdriver.RuleConfig{
		Name: "restart", EventPattern: `{"source":["aws.states"],"detail":{"status":["RUNNING"]}}`,
	}); err != nil {
		t.Fatalf("PutRule: %v", err)
	}

	// A constant Input keeps each execution's input small. With the default
	// envelope input, every hop nests the previous event inside the next one,
	// so the event grows until PutEvents rejects it at the 1 MB request limit
	// before the recursion guard is reached.
	if err := p.EventBridge.PutTargets(ctx, "", "restart", []ebdriver.Target{{ID: "sm", ARN: smArn, Input: "{}"}}); err != nil {
		t.Fatalf("PutTargets: %v", err)
	}

	if _, err := p.SFN.StartExecution(ctx, sfndriver.StartExecutionInput{StateMachineArn: smArn}); err != nil {
		t.Fatalf("StartExecution: %v", err)
	}

	execs, err := p.SFN.ListExecutions(ctx, smArn, "")
	if err != nil {
		t.Fatalf("ListExecutions: %v", err)
	}

	// The caller's execution plus one per permitted publish hop.
	if want := recursionguard.MaxDepth + 1; len(execs) != want {
		t.Fatalf("got %d executions, want %d", len(execs), want)
	}
}

// TestServicesWithoutEventsWiredStillWork pins the nil-safe seam: a service
// mock constructed standalone (no EventBridge wired) runs its lifecycle
// exactly as before.
func TestServicesWithoutEventsWiredStillWork(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions()

	params := ssm.New(opts)
	if _, _, err := params.PutParameter(ctx, psdriver.PutConfig{Name: "p", Value: "v", Type: "String"}); err != nil {
		t.Fatalf("PutParameter: %v", err)
	}

	if err := params.DeleteParameter(ctx, "p"); err != nil {
		t.Fatalf("DeleteParameter: %v", err)
	}

	compute := ec2.New(opts)

	insts, err := compute.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "ami-12345678", InstanceType: "t3.micro"}, 1)
	if err != nil {
		t.Fatalf("RunInstances: %v", err)
	}

	if err := compute.TerminateInstances(ctx, []string{insts[0].ID}); err != nil {
		t.Fatalf("TerminateInstances: %v", err)
	}
}

// TestStepFunctionsSettledExecutionPublishesTerminalEvent pins that, under
// AsyncSettle, a run that settles on its own publishes its terminal status
// change exactly once, at the first read that observes it settled.
func TestStepFunctionsSettledExecutionPublishesTerminalEvent(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	p := aws.New(config.WithClock(clock), config.WithAsyncSettle())
	ctx := context.Background()
	drain := captureEvents(t, p,
		`{"source":["aws.states"],"detail-type":["Step Functions Execution Status Change"]}`)

	smArn, _, _, err := p.SFN.CreateStateMachine(ctx, sfndriver.CreateStateMachineInput{
		Name:       "flow",
		Definition: `{"StartAt":"Done","States":{"Done":{"Type":"Pass","End":true}}}`,
		RoleArn:    "arn:aws:iam::123456789012:role/sfn",
	})
	if err != nil {
		t.Fatalf("CreateStateMachine: %v", err)
	}

	exec, err := p.SFN.StartExecution(ctx, sfndriver.StartExecutionInput{StateMachineArn: smArn, Name: "run-1"})
	if err != nil {
		t.Fatalf("StartExecution: %v", err)
	}

	if got := statuses(t, drain()); len(got) != 1 || got[0] != "RUNNING" {
		t.Fatalf("events at start = %v, want [RUNNING]", got)
	}

	clock.Advance(10 * time.Minute)

	for range 2 {
		got, derr := p.SFN.DescribeExecution(ctx, exec.ARN)
		if derr != nil {
			t.Fatalf("DescribeExecution: %v", derr)
		}

		if !got.StopDate.After(got.StartDate) {
			t.Fatalf("settled run stopDate %v must be after startDate %v", got.StopDate, got.StartDate)
		}
	}

	if got := statuses(t, drain()); len(got) != 1 || got[0] != "SUCCEEDED" {
		t.Fatalf("events after settling = %v, want exactly [SUCCEEDED]", got)
	}
}

func statuses(t *testing.T, events []lifecycleEvent) []string {
	t.Helper()

	out := make([]string, 0, len(events))
	for i := range events {
		s, _ := detailOf(t, &events[i])["status"].(string)
		out = append(out, s)
	}

	return out
}

// TestStepFunctionsRedriveFirstObservationKeepsOriginalFailure pins that when a
// redrive is the first call to observe a settled FAILED run, that run's own
// FAILED status change is still published before the redrive's.
func TestStepFunctionsRedriveFirstObservationKeepsOriginalFailure(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	p := aws.New(config.WithClock(clock), config.WithAsyncSettle())
	ctx := context.Background()
	drain := captureEvents(t, p,
		`{"source":["aws.states"],"detail-type":["Step Functions Execution Status Change"]}`)

	smArn, _, _, err := p.SFN.CreateStateMachine(ctx, sfndriver.CreateStateMachineInput{
		Name: "flaky",
		Definition: `{"StartAt":"Put","States":{"Put":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:putItem",
			"Parameters":{"TableName":"flaky2","Item":{"pk":{"S":"a"}}},"End":true}}}`,
		RoleArn: "arn:aws:iam::123456789012:role/sfn",
	})
	if err != nil {
		t.Fatalf("CreateStateMachine: %v", err)
	}

	exec, err := p.SFN.StartExecution(ctx, sfndriver.StartExecutionInput{StateMachineArn: smArn, Name: "run-1"})
	if err != nil {
		t.Fatalf("StartExecution: %v", err)
	}

	clock.Advance(10 * time.Minute)

	if err = p.DynamoDB.CreateTable(ctx, dbdriver.TableConfig{Name: "flaky2", PartitionKey: "pk"}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	if _, err = p.SFN.RedriveExecution(ctx, exec.ARN); err != nil {
		t.Fatalf("RedriveExecution: %v", err)
	}

	want := []string{"RUNNING", "FAILED", "RUNNING", "SUCCEEDED"}
	if got := statuses(t, drain()); len(got) != len(want) || got[1] != "FAILED" || got[3] != "SUCCEEDED" {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

// sageMakerEndpoint creates a model, endpoint config and endpoint named "ep".
func sageMakerEndpoint(t *testing.T, p *aws.Provider) {
	t.Helper()

	ctx := context.Background()

	if _, err := p.SageMaker.CreateModel(ctx, smdriver.ModelConfig{ModelName: "mdl"}); err != nil {
		t.Fatalf("CreateModel: %v", err)
	}

	if _, err := p.SageMaker.CreateEndpointConfig(ctx, smdriver.EndpointConfigSpec{
		ConfigName: "cfg",
		ProductionVariants: []smdriver.ProductionVariant{
			{VariantName: "AllTraffic", ModelName: "mdl", InstanceType: "ml.m5.large", InitialInstanceCount: 1, InitialVariantWeight: weightPtr(1.0)},
		},
	}); err != nil {
		t.Fatalf("CreateEndpointConfig: %v", err)
	}

	if _, err := p.SageMaker.CreateEndpoint(ctx, smdriver.EndpointSpec{EndpointName: "ep", ConfigName: "cfg"}); err != nil {
		t.Fatalf("CreateEndpoint: %v", err)
	}
}

// statusSequence returns "<detail-type>|<status>" per event, reading the status
// from the key the given detail field holds.
func statusSequence(t *testing.T, evs []lifecycleEvent, field string) []string {
	t.Helper()

	var out []string

	for i := range evs {
		d := detailOf(t, &evs[i])
		st, _ := d[field].(string)
		out = append(out, evs[i].DetailType+"|"+st)
	}

	return out
}

func requireSequence(t *testing.T, got, want []string) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("sequence = %v, want %v", got, want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sequence[%d] = %q, want %q (all: %v)", i, got[i], want[i], got)
		}
	}
}

// TestSageMakerEvents_AllTypes pins every SageMaker state-change event: source,
// detail-type, ordered statuses, resource ARNs and the per-type time format.
func TestSageMakerEvents_AllTypes(t *testing.T) { // T136
	p := aws.New()
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.sagemaker"]}`)

	if _, err := p.SageMaker.CreateTrainingJob(ctx, smdriver.TrainingJobConfig{JobName: "tj", OutputS3URI: "s3://b"}); err != nil {
		t.Fatalf("CreateTrainingJob: %v", err)
	}

	evs := drain()
	requireSequence(t, statusSequence(t, evs, "TrainingJobStatus"), []string{
		"SageMaker Training Job State Change|InProgress", "SageMaker Training Job State Change|Completed",
	})
	requireEnvelope(t, &evs[0], "aws.sagemaker", "SageMaker Training Job State Change")

	if want := "arn:aws:sagemaker:us-east-1:" + testAccountID + ":training-job/tj"; len(evs[0].Resources) != 1 || evs[0].Resources[0] != want {
		t.Fatalf("resources = %v, want [%s]", evs[0].Resources, want)
	}

	if _, ok := detailOf(t, &evs[0])["CreationTime"].(string); !ok {
		t.Fatalf("training CreationTime must be a string epoch-millis: %s", evs[0].Detail)
	}

	if _, err := p.SageMaker.CreateProcessingJob(ctx, smdriver.ProcessingJobConfig{JobName: "pj"}); err != nil {
		t.Fatalf("CreateProcessingJob: %v", err)
	}

	evs = drain()
	requireSequence(t, statusSequence(t, evs, "ProcessingJobStatus"), []string{
		"SageMaker Processing Job State Change|InProgress", "SageMaker Processing Job State Change|Completed",
	})

	if _, ok := detailOf(t, &evs[0])["CreationTime"].(float64); !ok {
		t.Fatalf("processing CreationTime must be a number: %s", evs[0].Detail)
	}

	if _, err := p.SageMaker.CreateTransformJob(ctx, smdriver.TransformJobConfig{JobName: "xf", ModelName: "mdl"}); err != nil {
		t.Fatalf("CreateTransformJob: %v", err)
	}

	requireSequence(t, statusSequence(t, drain(), "TransformJobStatus"), []string{
		"SageMaker Transform Job State Change|InProgress", "SageMaker Transform Job State Change|Completed",
	})

	if _, err := p.SageMaker.CreateHyperParameterTuningJob(ctx, smdriver.HyperParameterTuningJobConfig{JobName: "hp"}); err != nil {
		t.Fatalf("CreateHyperParameterTuningJob: %v", err)
	}

	requireSequence(t, statusSequence(t, drain(), "HyperParameterTuningJobStatus"), []string{
		"SageMaker HyperParameter Tuning Job State Change|InProgress", "SageMaker HyperParameter Tuning Job State Change|Completed",
	})

	sageMakerEndpoint(t, p)
	requireSequence(t, statusSequence(t, drain(), "EndpointStatus"), []string{
		"SageMaker Endpoint State Change|CREATING", "SageMaker Endpoint State Change|IN_SERVICE",
	})

	if err := p.SageMaker.DeleteEndpoint(ctx, "ep"); err != nil {
		t.Fatalf("DeleteEndpoint: %v", err)
	}

	requireSequence(t, statusSequence(t, drain(), "EndpointStatus"), []string{"SageMaker Endpoint State Change|DELETING"})
}

func TestSageMakerEvents_ModelPackageAndPipeline(t *testing.T) { // T136
	p := aws.New()
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.sagemaker"]}`)

	if _, err := p.SageMaker.CreateModelPackageGroup(ctx, smdriver.ModelPackageGroupSpec{GroupName: "grp"}); err != nil {
		t.Fatalf("CreateModelPackageGroup: %v", err)
	}

	pkg, err := p.SageMaker.CreateModelPackage(ctx, smdriver.ModelPackageSpec{GroupName: "grp"})
	if err != nil {
		t.Fatalf("CreateModelPackage: %v", err)
	}

	if _, err := p.SageMaker.UpdateModelPackage(ctx, pkg.PackageARN, "Approved"); err != nil {
		t.Fatalf("UpdateModelPackage: %v", err)
	}

	evs := drain()
	requireSequence(t, statusSequence(t, evs, "ModelApprovalStatus"), []string{
		"SageMaker Model Package State Change|PendingManualApproval", "SageMaker Model Package State Change|Approved",
	})

	if f, _ := detailOf(t, &evs[1])["UpdatedModelPackageFields"].([]any); len(f) != 1 || f[0] != "ModelApprovalStatus" {
		t.Fatalf("UpdatedModelPackageFields = %v", f)
	}

	if _, err := p.SageMaker.CreatePipeline(ctx, smdriver.PipelineSpec{PipelineName: "pl"}); err != nil {
		t.Fatalf("CreatePipeline: %v", err)
	}

	ex, err := p.SageMaker.StartPipelineExecution(ctx, "pl")
	if err != nil {
		t.Fatalf("StartPipelineExecution: %v", err)
	}

	evs = drain()
	requireSequence(t, statusSequence(t, evs, "currentPipelineExecutionStatus"), []string{
		"SageMaker Model Building Pipeline Execution Status Change|Executing",
		"SageMaker Model Building Pipeline Execution Status Change|Succeeded",
	})

	if len(evs[1].Resources) != 2 || evs[1].Resources[1] != ex.ExecutionARN {
		t.Fatalf("pipeline event resources = %v, want [pipeline, %s]", evs[1].Resources, ex.ExecutionARN)
	}

	if prev := detailOf(t, &evs[1])["previousPipelineExecutionStatus"]; prev != "Executing" {
		t.Fatalf("previous status = %v, want Executing", prev)
	}
}

func TestSageMakerEvents_RuleMatchAndContentFilter(t *testing.T) { // T137
	p := aws.New()
	ctx := context.Background()
	drain := captureEvents(t, p,
		`{"source":["aws.sagemaker"],"detail-type":["SageMaker Training Job State Change"],"detail":{"TrainingJobStatus":["Completed"]}}`)

	if _, err := p.SageMaker.CreateTrainingJob(ctx, smdriver.TrainingJobConfig{JobName: "tj"}); err != nil {
		t.Fatalf("CreateTrainingJob: %v", err)
	}

	evs := drain()
	if len(evs) != 1 || detailOf(t, &evs[0])["TrainingJobStatus"] != "Completed" {
		t.Fatalf("status filter delivered %d events, want exactly the Completed one", len(evs))
	}

	other := aws.New()
	miss := captureEvents(t, other, `{"source":["aws.sagemaker"],"detail-type":["SageMaker Endpoint State Change"]}`)

	if _, err := other.SageMaker.CreateTrainingJob(ctx, smdriver.TrainingJobConfig{JobName: "tj"}); err != nil {
		t.Fatalf("CreateTrainingJob: %v", err)
	}

	if got := miss(); len(got) != 0 {
		t.Fatalf("mismatched detail-type delivered %d events", len(got))
	}
}

func TestSageMakerEvents_UnwiredAndPublishError(t *testing.T) { // T138
	m := smmock.New(config.NewOptions())
	ctx := context.Background()

	if _, err := m.CreateTrainingJob(ctx, smdriver.TrainingJobConfig{JobName: "tj"}); err != nil {
		t.Fatalf("unwired CreateTrainingJob: %v", err)
	}

	m.SetEventPublisher(nil)

	if _, err := m.CreateTrainingJob(ctx, smdriver.TrainingJobConfig{JobName: "tj2"}); err != nil {
		t.Fatalf("CreateTrainingJob after SetEventPublisher(nil): %v", err)
	}

	// A wired bus with no rules still lets every call succeed.
	p := aws.New()
	if _, err := p.SageMaker.CreateTrainingJob(ctx, smdriver.TrainingJobConfig{JobName: "tj"}); err != nil {
		t.Fatalf("CreateTrainingJob with no rules: %v", err)
	}
}

// TestSageMakerEvents_AsyncSettleTransitions pins the --async-settle contract:
// the first state is published when the call returns, the terminal state is
// published once when the resource settles (the first read after it), and
// repeated reads never publish duplicates. A rule on EndpointStatus IN_SERVICE
// therefore fires under async settle, which is what people wire these events for.
func TestSageMakerEvents_AsyncSettleTransitions(t *testing.T) { // T139
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	p := aws.New(config.WithClock(clock), config.WithAsyncSettle())
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.sagemaker"],"detail-type":["SageMaker Endpoint State Change"]}`)

	sageMakerEndpoint(t, p)
	requireSequence(t, statusSequence(t, drain(), "EndpointStatus"), []string{"SageMaker Endpoint State Change|CREATING"})

	// Still settling: a read publishes nothing.
	if _, err := p.SageMaker.DescribeEndpoint(ctx, "ep"); err != nil {
		t.Fatalf("DescribeEndpoint: %v", err)
	}

	if got := drain(); len(got) != 0 {
		t.Fatalf("a read while Creating published %d events, want none", len(got))
	}

	clock.Advance(time.Hour)

	for range 3 {
		if _, err := p.SageMaker.DescribeEndpoint(ctx, "ep"); err != nil {
			t.Fatalf("DescribeEndpoint: %v", err)
		}
	}

	requireSequence(t, statusSequence(t, drain(), "EndpointStatus"), []string{"SageMaker Endpoint State Change|IN_SERVICE"})

	// An update settles the same way: UPDATING at the call, IN_SERVICE once settled.
	if _, err := p.SageMaker.CreateEndpointConfig(ctx, smdriver.EndpointConfigSpec{
		ConfigName:         "cfg2",
		ProductionVariants: []smdriver.ProductionVariant{{VariantName: "AllTraffic", ModelName: "mdl", InstanceType: "ml.m5.large", InitialInstanceCount: 2, InitialVariantWeight: weightPtr(1.0)}},
	}); err != nil {
		t.Fatalf("CreateEndpointConfig: %v", err)
	}

	if _, err := p.SageMaker.UpdateEndpoint(ctx, smdriver.UpdateEndpointSpec{EndpointName: "ep", ConfigName: "cfg2"}); err != nil {
		t.Fatalf("UpdateEndpoint: %v", err)
	}

	requireSequence(t, statusSequence(t, drain(), "EndpointStatus"), []string{"SageMaker Endpoint State Change|UPDATING"})

	clock.Advance(time.Hour)

	for range 2 {
		if _, err := p.SageMaker.DescribeEndpoint(ctx, "ep"); err != nil {
			t.Fatalf("DescribeEndpoint: %v", err)
		}
	}

	requireSequence(t, statusSequence(t, drain(), "EndpointStatus"), []string{"SageMaker Endpoint State Change|IN_SERVICE"})
}

// TestSageMakerEvents_AsyncSettleTerminalJob: a training job publishes InProgress
// at the call and Completed once, when it settles (any read after that).
func TestSageMakerEvents_AsyncSettleTerminalJob(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	p := aws.New(config.WithClock(clock), config.WithAsyncSettle())
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.sagemaker"],"detail-type":["SageMaker Training Job State Change"]}`)

	if _, err := p.SageMaker.CreateTrainingJob(ctx, smdriver.TrainingJobConfig{JobName: "tj"}); err != nil {
		t.Fatalf("CreateTrainingJob: %v", err)
	}

	requireSequence(t, statusSequence(t, drain(), "TrainingJobStatus"), []string{"SageMaker Training Job State Change|InProgress"})

	clock.Advance(time.Hour)

	for range 3 {
		if _, err := p.SageMaker.DescribeTrainingJob(ctx, "tj"); err != nil {
			t.Fatalf("DescribeTrainingJob: %v", err)
		}
	}

	requireSequence(t, statusSequence(t, drain(), "TrainingJobStatus"), []string{"SageMaker Training Job State Change|Completed"})

	// Listing settled jobs again publishes nothing more.
	if _, err := p.SageMaker.ListTrainingJobs(ctx, smdriver.ListOptions{}); err != nil {
		t.Fatalf("ListTrainingJobs: %v", err)
	}

	if got := drain(); len(got) != 0 {
		t.Fatalf("a repeat list published %d events, want none", len(got))
	}
}

// weightPtr returns a pointer to a variant weight (the driver field is a pointer: nil means "omitted").
func weightPtr(v float64) *float64 { return &v }

// A training job that has not started or finished carries no start or end time
// in its event, rather than the string "0".
func TestSageMakerEvents_UnsetTrainingTimesAreOmitted(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	p := aws.New(config.WithClock(clock), config.WithAsyncSettle())
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.sagemaker"],"detail-type":["SageMaker Training Job State Change"]}`)

	if _, err := p.SageMaker.CreateTrainingJob(ctx, smdriver.TrainingJobConfig{JobName: "tj"}); err != nil {
		t.Fatalf("CreateTrainingJob: %v", err)
	}

	evs := drain()
	if len(evs) != 1 {
		t.Fatalf("got %d events, want 1 (InProgress)", len(evs))
	}

	d := detailOf(t, &evs[0])
	for _, key := range []string{"TrainingEndTime"} {
		if v, present := d[key]; present {
			t.Fatalf("an unfinished job's event carries %s = %v, want it omitted", key, v)
		}
	}

	if d["CreationTime"] == nil || d["CreationTime"] == "0" {
		t.Fatalf("CreationTime = %v, want the creation time in epoch milliseconds", d["CreationTime"])
	}
}

// TestCodeArtifactPackageVersionEvents pins that publishing, archiving and
// deleting a package version reach a rule target through the real EventBridge
// bus with the documented envelope and detail.
func TestCodeArtifactPackageVersionEvents(t *testing.T) {
	p := aws.New()
	ctx := context.Background()
	drain := captureEvents(t, p, `{"source":["aws.codeartifact"],"detail-type":["CodeArtifact Package Version State Change"]}`)

	if _, err := p.CodeArtifact.CreateDomain(ctx, &cadriver.CreateDomainInput{Name: "dom"}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.CodeArtifact.CreateRepository(ctx, &cadriver.CreateRepositoryInput{Domain: "dom", Repository: "repo"}); err != nil {
		t.Fatal(err)
	}

	ref := cadriver.PackageRef{Domain: "dom", Repository: "repo", Format: "generic", Namespace: "ns", Package: "pkg"}
	content := []byte("x")

	if _, err := p.CodeArtifact.PublishPackageVersion(ctx, &cadriver.PublishInput{
		Ref: ref, Version: "1.0.0", AssetName: "f",
		SHA256: "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881", Content: content,
	}); err != nil {
		t.Fatalf("PublishPackageVersion: %v", err)
	}

	if _, err := p.CodeArtifact.UpdatePackageVersionsStatus(ctx, &cadriver.UpdateStatusInput{
		VersionsInput: cadriver.VersionsInput{Ref: ref, Versions: []string{"1.0.0"}}, TargetStatus: cadriver.VersionStatusArchived,
	}); err != nil {
		t.Fatalf("UpdatePackageVersionsStatus: %v", err)
	}

	if _, err := p.CodeArtifact.DeletePackageVersions(ctx, &cadriver.VersionsInput{Ref: ref, Versions: []string{"1.0.0"}}); err != nil {
		t.Fatalf("DeletePackageVersions: %v", err)
	}

	evs := drain()
	if len(evs) != 3 {
		t.Fatalf("events = %d, want 3", len(evs))
	}

	requireEnvelope(t, &evs[0], "aws.codeartifact", "CodeArtifact Package Version State Change")

	if want := "arn:aws:codeartifact:us-east-1:" + testAccountID + ":package/dom/repo/generic/ns/pkg"; len(evs[0].Resources) != 1 || evs[0].Resources[0] != want {
		t.Fatalf("resources = %v, want [%s]", evs[0].Resources, want)
	}

	wantOps := []struct{ op, state string }{{"Created", "Published"}, {"Updated", "Archived"}, {"Deleted", "Archived"}}

	for i, w := range wantOps {
		d := detailOf(t, &evs[i])
		if d["operationType"] != w.op || d["packageVersionState"] != w.state || d["packageName"] != "pkg" ||
			d["domainOwner"] != testAccountID || d["repositoryAdministrator"] != testAccountID {
			t.Errorf("event %d detail = %s", i, evs[i].Detail)
		}

		if seq, _ := d["sequenceNumber"].(float64); int(seq) != i+1 {
			t.Errorf("event %d sequenceNumber = %v, want %d", i, d["sequenceNumber"], i+1)
		}
	}
}
