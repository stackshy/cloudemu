package backup_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

func TestFrameworks(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	in := &driver.Framework{
		Name: "fw", Controls: []driver.FrameworkControl{{ControlName: "BACKUP_RECOVERY_POINT_ENCRYPTED"}}, Tags: map[string]string{"a": "b"},
	}

	f, err := m.CreateFramework(ctx, in)
	requireNoError(t, err)

	// The stored framework must not share memory with the input or the output.
	in.Controls[0].ControlName, f.Controls[0].ControlName = "X", "Y"

	got, err := m.DescribeFramework(ctx, "fw")
	requireNoError(t, err)

	if got.Controls[0].ControlName != "BACKUP_RECOVERY_POINT_ENCRYPTED" {
		t.Fatalf("control = %s: stored state is aliased", got.Controls[0].ControlName)
	}

	_, err = m.CreateFramework(ctx, in)
	requireException(t, err, driver.ExAlreadyExists)
	_, err = m.CreateFramework(ctx, &driver.Framework{Name: "1bad", Controls: in.Controls})
	requireException(t, err, driver.ExInvalidParameter)
	_, err = m.CreateFramework(ctx, &driver.Framework{Name: "none"})
	requireException(t, err, driver.ExMissingParameter)

	requireNoError(t, m.TagResource(ctx, got.Arn, map[string]string{"c": "d"}))

	tags, _, err := m.ListTags(ctx, got.Arn, driver.Page{})
	requireNoError(t, err)

	if len(tags) != 2 {
		t.Fatalf("tags = %v, want two", tags)
	}

	text := "new"
	_, err = m.UpdateFramework(ctx, &driver.UpdateFrameworkInput{Name: "fw", Description: &text})
	requireNoError(t, err)

	got, err = m.DescribeFramework(ctx, "fw")
	requireNoError(t, err)

	if got.Description != "new" || len(got.Controls) != 1 {
		t.Fatalf("framework = %+v, want the new description and the old controls", got)
	}

	requireNoError(t, m.DeleteFramework(ctx, "fw"))
	requireException(t, m.DeleteFramework(ctx, "fw"), driver.ExResourceNotFound)
}

func TestReportPlans(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	channel := &driver.ReportDeliveryChannel{S3BucketName: "b"}

	_, err := m.CreateReportPlan(ctx, &driver.ReportPlan{Name: "rp", DeliveryChannel: channel, Setting: &driver.ReportSetting{ReportTemplate: "NOPE"}})
	requireException(t, err, driver.ExInvalidParameter)
	_, err = m.CreateReportPlan(ctx, &driver.ReportPlan{Name: "rp", DeliveryChannel: channel})
	requireException(t, err, driver.ExMissingParameter)

	_, err = m.CreateReportPlan(ctx, &driver.ReportPlan{
		Name: "rp", DeliveryChannel: channel, Setting: &driver.ReportSetting{ReportTemplate: "BACKUP_JOB_REPORT"},
	})
	requireNoError(t, err)

	_, err = m.UpdateReportPlan(ctx, &driver.UpdateReportPlanInput{
		Name: "rp", DeliveryChannel: &driver.ReportDeliveryChannel{S3BucketName: "b", Formats: []string{"PDF"}},
	})
	requireException(t, err, driver.ExInvalidParameter)

	p, err := m.DescribeReportPlan(ctx, "rp")
	requireNoError(t, err)

	if len(p.DeliveryChannel.Formats) != 0 {
		t.Fatalf("a rejected update changed the plan: %+v", p.DeliveryChannel)
	}

	requireNoError(t, m.DeleteReportPlan(ctx, "rp"))
}

func TestRestoreTesting(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	points := &driver.RestoreTestingRecoveryPointSelection{
		Algorithm: "LATEST_WITHIN_WINDOW", IncludeVaults: []string{"*"}, RecoveryPointTypes: []string{"SNAPSHOT"},
	}

	_, err := m.CreateRestoreTestingPlan(ctx, &driver.RestoreTestingPlan{Name: "p", ScheduleExpression: "cron(0 1 ? * * *)"})
	requireException(t, err, driver.ExMissingParameter)

	p, err := m.CreateRestoreTestingPlan(ctx, &driver.RestoreTestingPlan{Name: "p", ScheduleExpression: "cron(0 1 ? * * *)", Selection: points})
	requireNoError(t, err)

	if p.StartWindowHours != 24 || p.Selection.SelectionWindowDays != 30 {
		t.Fatalf("defaults = %d hours, %d days, want 24 and 30", p.StartWindowHours, p.Selection.SelectionWindowDays)
	}

	sel := &driver.RestoreTestingSelection{PlanName: "p", Name: "s", IamRoleArn: testRole, ProtectedResourceType: "EBS"}
	_, err = m.CreateRestoreTestingSelection(ctx, &driver.RestoreTestingSelection{PlanName: "none", Name: "s", IamRoleArn: testRole, ProtectedResourceType: "EBS"})
	requireException(t, err, driver.ExResourceNotFound)
	_, err = m.CreateRestoreTestingSelection(ctx, sel)
	requireNoError(t, err)
	_, err = m.CreateRestoreTestingSelection(ctx, sel)
	requireException(t, err, driver.ExAlreadyExists)

	requireException(t, m.DeleteRestoreTestingPlan(ctx, "p"), driver.ExInvalidRequest)
	requireNoError(t, m.DeleteRestoreTestingSelection(ctx, "p", "s"))
	requireNoError(t, m.DeleteRestoreTestingPlan(ctx, "p"))
}

func TestGetBackupPlanFromJSON(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, err := m.GetBackupPlanFromJSON(ctx, &driver.PlanBody{BackupPlanName: "p", Rules: []driver.Rule{{RuleName: "r"}}})
	requireException(t, err, driver.ExMissingParameter)

	plan, err := m.GetBackupPlanFromJSON(ctx, &driver.PlanBody{BackupPlanName: "p", Rules: []driver.Rule{{RuleName: "r", TargetBackupVaultName: "v"}}})
	requireNoError(t, err)

	if plan.Rules[0].RuleID == "" {
		t.Fatal("the rule has no RuleId")
	}

	if stored, _, _ := m.ListBackupPlans(ctx, driver.Page{}); len(stored) != 0 {
		t.Fatal("GetBackupPlanFromJSON stored a plan")
	}
}
