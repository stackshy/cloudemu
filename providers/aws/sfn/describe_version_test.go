package sfn_test

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// TestDescribeVersion: a version ARN answers the state machine as it was
// published, whatever changed since.
func TestDescribeVersion(t *testing.T) {
	m := newMock(t)

	arn, version, _, err := m.CreateStateMachine(t.Context(), driver.CreateStateMachineInput{
		Name: "sm", Definition: definition, RoleArn: "arn:aws:iam::123456789012:role/one", Publish: true,
	})
	if err != nil {
		t.Fatalf("CreateStateMachine: %v", err)
	}

	if _, err = m.UpdateStateMachine(t.Context(), driver.UpdateStateMachineInput{ARN: arn, RoleArn: "arn:aws:iam::123456789012:role/two"}); err != nil {
		t.Fatalf("UpdateStateMachine: %v", err)
	}

	got, err := m.DescribeStateMachine(t.Context(), version)
	if err != nil {
		t.Fatalf("DescribeStateMachine(%s): %v", version, err)
	}

	if got.ARN != version || got.Name != "sm" || got.RoleArn != "arn:aws:iam::123456789012:role/one" {
		t.Fatalf("version = %s %s %s, want the published one", got.ARN, got.Name, got.RoleArn)
	}

	if _, err = m.DescribeStateMachine(t.Context(), arn+":9"); !cerrors.IsNotFound(err) {
		t.Fatalf("a version nobody published: %v, want NotFound", err)
	}
}
