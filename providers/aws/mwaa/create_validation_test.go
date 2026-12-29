package mwaa_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/mwaa/driver"
)

func TestCreateEnvironmentRequiredMembers(t *testing.T) {
	const absent = ""

	cases := []struct {
		name, field, value string
		ok                 bool
	}{
		{"role absent", "ExecutionRoleArn", absent, false},
		{"role null", "ExecutionRoleArn", `null`, false},
		{"role empty", "ExecutionRoleArn", `""`, false},
		{"role not a string", "ExecutionRoleArn", `5`, false},
		{"bucket absent", "SourceBucketArn", absent, false},
		{"bucket null", "SourceBucketArn", `null`, false},
		{"bucket empty", "SourceBucketArn", `""`, false},
		{"dag path absent", "DagS3Path", absent, false},
		{"dag path null", "DagS3Path", `null`, false},
		{"dag path empty", "DagS3Path", `""`, true},
		{"network absent", "NetworkConfiguration", absent, false},
		{"network null", "NetworkConfiguration", `null`, false},
		{"network without subnets", "NetworkConfiguration", `{"SecurityGroupIds":["sg-1"]}`, false},
		{"one subnet", "NetworkConfiguration", `{"SubnetIds":["subnet-1"]}`, false},
		{"three subnets", "NetworkConfiguration", `{"SubnetIds":["subnet-1","subnet-2","subnet-3"]}`, false},
		{"empty subnet id", "NetworkConfiguration", `{"SubnetIds":["subnet-1",""]}`, false},
		{"null subnet id", "NetworkConfiguration", `{"SubnetIds":["subnet-1",null]}`, false},
		{"two subnets, no security groups", "NetworkConfiguration", `{"SubnetIds":["subnet-1","subnet-2"]}`, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseConfig()
			if tc.value == absent {
				delete(cfg, tc.field)
			} else {
				cfg[tc.field] = json.RawMessage(tc.value)
			}

			checkCreate(t, &driver.CreateEnvironmentInput{Name: "env", Config: cfg}, tc.ok)
		})
	}

	t.Run("no config", func(t *testing.T) {
		checkCreate(t, &driver.CreateEnvironmentInput{Name: "env"}, false)
	})
}

func TestCreateEnvironmentName(t *testing.T) {
	cases := []struct {
		name string
		ok   bool
	}{
		{"", false},
		{" ", false},
		{"my env", false},
		{"1abc", false},
		{"-abc", false},
		{"_abc", false},
		{"my.env", false},
		{"env\n", false},
		{"énv", false},
		{strings.Repeat("a", 81), false},
		{"a", true},
		{"My_env-1", true},
		{strings.Repeat("a", 80), true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkCreate(t, &driver.CreateEnvironmentInput{Name: tc.name, Config: baseConfig()}, tc.ok)
		})
	}
}

// checkCreate creates one environment in a new mock. A refusal must be a
// ValidationException that stores nothing.
func checkCreate(t *testing.T, in *driver.CreateEnvironmentInput, ok bool) {
	t.Helper()

	m := newMock()
	ctx := context.Background()

	_, err := m.CreateEnvironment(ctx, in)

	names, _, listErr := m.ListEnvironments(ctx, driver.Page{})
	requireNoError(t, listErr)

	if ok {
		requireNoError(t, err)

		if len(names) != 1 {
			t.Fatalf("environments = %v, want one", names)
		}

		return
	}

	var apiErr *cerrors.Error
	if !asAPIError(err, &apiErr) || apiErr.Reason != driver.ExValidation {
		t.Fatalf("got %v, want ValidationException", err)
	}

	if len(names) != 0 {
		t.Fatalf("refused create stored %v", names)
	}
}
