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

// The workers of an environment scale between MinWorkers and MaxWorkers, so a
// minimum above the maximum is refused at create, as AWS does.
func TestCreateEnvironmentWorkerLimits(t *testing.T) {
	const absent = ""

	cases := []struct {
		name, min, max string
		ok             bool
	}{
		{"minimum above maximum", "9", "2", false},
		{"minimum far above maximum", "9", "8", false},
		{"minimum below maximum", "2", "9", true},
		{"minimum equal to maximum", "3", "3", true},
		{"neither sent", absent, absent, true},
		{"minimum only", "9", absent, true},
		{"maximum only", absent, "2", true},
		{"minimum null", "null", "2", true},
		{"maximum null", "9", "null", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseConfig()
			for field, value := range map[string]string{"MinWorkers": tc.min, "MaxWorkers": tc.max} {
				if value == absent {
					delete(cfg, field)
					continue
				}

				cfg[field] = json.RawMessage(value)
			}

			checkCreate(t, &driver.CreateEnvironmentInput{Name: "env", Config: cfg}, tc.ok)
		})
	}
}

// An update is checked against the pair the environment would hold afterwards:
// a PATCH may send only one of the two counts, and a refused update must leave
// the stored environment untouched.
func TestUpdateEnvironmentWorkerLimits(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	create(t, m, "u") // MinWorkers 1, MaxWorkers 10

	cases := []struct {
		name string
		cfg  map[string]json.RawMessage
		ok   bool
	}{
		{"minimum above the stored maximum", map[string]json.RawMessage{"MinWorkers": json.RawMessage(`11`)}, false},
		{"maximum below the stored minimum", map[string]json.RawMessage{"MaxWorkers": json.RawMessage(`0`)}, false},
		{"minimum above the sent maximum", map[string]json.RawMessage{
			"MinWorkers": json.RawMessage(`9`), "MaxWorkers": json.RawMessage(`2`),
		}, false},
		{"minimum and maximum in order", map[string]json.RawMessage{
			"MinWorkers": json.RawMessage(`2`), "MaxWorkers": json.RawMessage(`8`),
		}, true},
		{"only the maximum", map[string]json.RawMessage{"MaxWorkers": json.RawMessage(`20`)}, true},
		{"only the minimum", map[string]json.RawMessage{"MinWorkers": json.RawMessage(`2`)}, true},
		// A member the PATCH sends as null or as a nil raw message is known to
		// be unknown: there is no stored maximum to be above after the merge.
		{"maximum sent as a nil message", map[string]json.RawMessage{
			"MinWorkers": json.RawMessage(`21`), "MaxWorkers": nil,
		}, true},
		{"maximum sent as null", map[string]json.RawMessage{
			"MinWorkers": json.RawMessage(`21`), "MaxWorkers": json.RawMessage(`null`),
		}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before, err := m.GetEnvironment(ctx, "u")
			requireNoError(t, err)

			_, err = m.UpdateEnvironment(ctx, &driver.UpdateEnvironmentInput{Name: "u", Config: tc.cfg})

			after, getErr := m.GetEnvironment(ctx, "u")
			requireNoError(t, getErr)

			if tc.ok {
				requireNoError(t, err)
				// The update is what the environment holds now.
				for field, value := range tc.cfg {
					if string(after.Config[field]) != string(value) {
						t.Fatalf("%s = %s, want %s", field, after.Config[field], value)
					}
				}

				return
			}

			var apiErr *cerrors.Error
			if !asAPIError(err, &apiErr) || apiErr.Reason != driver.ExValidation {
				t.Fatalf("got %v, want ValidationException", err)
			}

			if string(after.Config["MinWorkers"]) != string(before.Config["MinWorkers"]) ||
				string(after.Config["MaxWorkers"]) != string(before.Config["MaxWorkers"]) {
				t.Fatalf("refused update changed the workers: got %s/%s, want %s/%s",
					after.Config["MinWorkers"], after.Config["MaxWorkers"],
					before.Config["MinWorkers"], before.Config["MaxWorkers"])
			}
		})
	}
}
