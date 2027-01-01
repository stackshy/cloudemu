package aws_test

import (
	"context"
	"strings"
	"testing"
	"time"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	backupdriver "github.com/stackshy/cloudemu/v2/services/backup/driver"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// TestBackupJobReachesEventBridgeAndSNS runs a backup job against the wired
// provider and reads its event and its vault notification from SQS queues.
func TestBackupJobReachesEventBridgeAndSNS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS(config.WithClock(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))))

	check := func(err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}
	}

	queue := func(name string) *mqdriver.QueueInfo {
		t.Helper()

		q, err := p.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: name})
		check(err)

		return q
	}

	events, notes := queue("events"), queue("notes")

	_, err := p.EventBridge.PutRule(ctx, &ebdriver.RuleConfig{Name: "backup", EventPattern: `{"source":["aws.backup"]}`, State: "ENABLED"})
	check(err)
	check(p.EventBridge.PutTargets(ctx, "default", "backup", []ebdriver.Target{{ID: "q", ARN: events.ARN}}))

	topic, err := p.SNS.CreateTopic(ctx, notifdriver.TopicConfig{Name: "backups"})
	check(err)
	_, err = p.SNS.Subscribe(ctx, notifdriver.SubscriptionConfig{TopicID: "backups", Protocol: "sqs", Endpoint: notes.ARN})
	check(err)

	check(p.DynamoDB.CreateTable(ctx, dbdriver.TableConfig{Name: "orders", PartitionKey: "id"}))

	_, err = p.Backup.CreateBackupVault(ctx, &backupdriver.CreateVaultInput{Name: "vault"})
	check(err)
	check(p.Backup.PutBackupVaultNotifications(ctx, &backupdriver.PutVaultNotificationsInput{
		Name: "vault", SNSTopicArn: topic.ResourceID, BackupVaultEvents: []string{"BACKUP_JOB_SUCCESSFUL"},
	}))

	_, err = p.Backup.StartBackupJob(ctx, &backupdriver.StartBackupJobInput{
		BackupVaultName: "vault", ResourceArn: "arn:aws:dynamodb:us-east-1:123456789012:table/orders",
		IamRoleArn: "arn:aws:iam::123456789012:role/backup",
	})
	check(err)

	bodies := func(q *mqdriver.QueueInfo) []string {
		t.Helper()

		got, err := p.SQS.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 10})
		check(err)

		out := make([]string, 0, len(got))
		for i := range got {
			out = append(out, got[i].Body)
		}

		return out
	}

	// CREATED, RUNNING and COMPLETED of the job, and the recovery point.
	if got := bodies(events); len(got) != 4 {
		t.Fatalf("%d events, want 4: %v", len(got), got)
	}

	if got := bodies(notes); len(got) != 1 || !strings.Contains(got[0], "was completed successfully") {
		t.Fatalf("notifications = %v, want one about the completed job", got)
	}
}
