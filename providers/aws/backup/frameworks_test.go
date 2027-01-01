package backup_test

import (
	"context"
	"strings"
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

func TestFrameworkLimits(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	control := func(tags map[string]string) []driver.FrameworkControl {
		return []driver.FrameworkControl{{ControlName: "C", ControlScope: &driver.ControlScope{Tags: tags}}}
	}
	one, two := control(map[string]string{"a": "1"}), control(map[string]string{"a": "1", "b": "2"})

	// The limit counts characters, not bytes.
	_, err := m.CreateFramework(ctx, &driver.Framework{Name: "fw", Description: strings.Repeat("é", 1024), Controls: one})
	requireNoError(t, err)
	_, err = m.CreateFramework(ctx, &driver.Framework{Name: "long", Description: strings.Repeat("é", 1025), Controls: one})
	requireException(t, err, driver.ExInvalidParameter)

	_, err = m.CreateFramework(ctx, &driver.Framework{Name: "two", Controls: two})
	requireException(t, err, driver.ExInvalidParameter)
	_, err = m.UpdateFramework(ctx, &driver.UpdateFrameworkInput{Name: "fw", Controls: two})
	requireException(t, err, driver.ExInvalidParameter)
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
	created, err := m.CreateRestoreTestingSelection(ctx, sel)
	requireNoError(t, err)
	updated, err := m.UpdateRestoreTestingSelection(ctx, &driver.UpdateRestoreTestingSelectionInput{PlanName: "p", Name: "s"})
	requireNoError(t, err)

	if created.PlanArn != p.Arn || updated.PlanArn != p.Arn {
		t.Fatalf("plan ARN of the selection = %q and %q, want %q", created.PlanArn, updated.PlanArn, p.Arn)
	}

	_, err = m.CreateRestoreTestingSelection(ctx, sel)
	requireException(t, err, driver.ExAlreadyExists)

	mixed := []string{"*", testVolume}
	_, err = m.UpdateRestoreTestingSelection(ctx, &driver.UpdateRestoreTestingSelectionInput{PlanName: "p", Name: "s", ProtectedResourceArns: mixed})
	requireException(t, err, driver.ExInvalidParameter)
	_, err = m.CreateRestoreTestingSelection(ctx, &driver.RestoreTestingSelection{
		PlanName: "p", Name: "mixed", IamRoleArn: testRole, ProtectedResourceType: "EBS", ProtectedResourceArns: mixed,
	})
	requireException(t, err, driver.ExInvalidParameter)
	_, err = m.UpdateRestoreTestingSelection(ctx, &driver.UpdateRestoreTestingSelectionInput{PlanName: "p", Name: "s", ProtectedResourceArns: mixed[:1]})
	requireNoError(t, err)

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

func TestExportBackupPlanTemplate(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	// A plan that could not be imported again is refused.
	_, err := m.CreateBackupPlan(ctx, &driver.CreatePlanInput{Body: driver.PlanBody{BackupPlanName: "p", Rules: []driver.Rule{{}}}})
	requireException(t, err, driver.ExMissingParameter)

	_, err = m.ExportBackupPlanTemplate(ctx, "none")
	requireException(t, err, driver.ExResourceNotFound)

	plan, err := m.CreateBackupPlan(ctx, &driver.CreatePlanInput{Body: driver.PlanBody{
		BackupPlanName: "p", Rules: []driver.Rule{{RuleName: "r", TargetBackupVaultName: "v"}},
	}})
	requireNoError(t, err)

	body, err := m.ExportBackupPlanTemplate(ctx, plan.BackupPlanID)
	requireNoError(t, err)

	if body.BackupPlanName != "p" || len(body.Rules) != 1 || body.Rules[0].RuleID != "" {
		t.Fatalf("template = %+v, want the plan without rule ids", body)
	}

	stored, _, err := m.GetBackupPlan(ctx, plan.BackupPlanID, "")
	requireNoError(t, err)

	if stored.Current().Body.Rules[0].RuleID == "" {
		t.Fatal("the export removed the rule id of the stored plan")
	}
}

// TestDerivedStatuses checks Go callers see the statuses the API answers.
func TestDerivedStatuses(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	j := e.start(t)
	if j.State != driver.StateCompleted || j.PercentDone != 100 || j.MessageCategory != driver.MessageCategorySuccess {
		t.Fatalf("job = %s, %v%%, %q", j.State, j.PercentDone, j.MessageCategory)
	}

	_, err := e.CreateFramework(ctx, &driver.Framework{Name: "fw", Controls: []driver.FrameworkControl{{ControlName: "c"}}})
	requireNoError(t, err)
	f, err := e.DescribeFramework(ctx, "fw")
	requireNoError(t, err)

	if f.Status != driver.FrameworkActive || f.DeploymentStatus != driver.DeploymentCompleted {
		t.Fatalf("framework = %q, %q", f.Status, f.DeploymentStatus)
	}
}
