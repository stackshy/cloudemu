package emr_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// firstPage returns the entries of a page that has to succeed.
func firstPage[T any](items []T, _ string, err error) []T { return must(items, err) }

// everyPage walks a list from its first page to its last.
func everyPage[T any](t *testing.T, list func(marker string) ([]T, string, error)) []T {
	t.Helper()

	var all []T

	for marker := ""; ; {
		items, next, err := list(marker)
		if err != nil {
			t.Fatal(err)
		}

		if all = append(all, items...); next == "" {
			return all
		}

		marker = next
	}
}

func labels(t *testing.T, m *emr.Mock, f driver.ReleaseLabelFilter) []string {
	t.Helper()

	return everyPage(t, func(marker string) ([]string, string, error) {
		f.NextToken = marker

		return m.ListReleaseLabels(t.Context(), f)
	})
}

// pagedList is one list of the provider that has more than a page of entries.
type pagedList struct {
	name string
	size int
	keys func(marker string) ([]string, string, error)
	// remove takes the entry with the given key off the list, nil when the API
	// has no way to.
	remove func(key string) error
}

func keysOf[T any](key func(T) string) func(items []T, next string, err error) ([]string, string, error) {
	return func(items []T, next string, err error) ([]string, string, error) {
		out := make([]string, 0, len(items))
		for _, x := range items {
			out = append(out, key(x))
		}

		return out, next, err
	}
}

// pagedLists fills a mock with 60 entries for each list, and 2,040 instances.
func pagedLists(t *testing.T) []pagedList {
	t.Helper()

	const count = 60

	m, clock := newMock(t, false)
	ctx := t.Context()

	for range count - 1 {
		launch(t, m, true)
	}

	c := launch(t, m, true)
	groups := make([]driver.InstanceGroupConfigInput, count)
	many := make([]driver.StepConfig, 0, count)
	studio := must(m.CreateStudio(ctx, namedStudio("s")))

	for i := range count {
		name := fmt.Sprintf("n%02d", i)
		groups[i] = driver.InstanceGroupConfigInput{InstanceType: ptr("m5.xlarge"), InstanceCount: ptr(int32(34)), InstanceRole: "TASK"}
		many = append(many, steps(name)...)

		if i > 0 {
			must(m.CreateStudio(ctx, namedStudio(name)))
		}

		if i%2 == 0 { // pairs share a creation time
			clock.Advance(time.Millisecond)
		}

		must(m.CreateSecurityConfiguration(ctx, name, "{}"))

		if err := m.CreateStudioSessionMapping(ctx, mapping(studio.ID, name)); err != nil {
			t.Fatal(err)
		}

		must(m.StartNotebookExecution(ctx, &driver.StartNotebookExecutionInput{
			RelativePath: "n.ipynb", ServiceRole: "r",
			NotebookExecutionSettings: driver.NotebookExecutionSettings{
				EditorID: "e", ExecutionEngine: &driver.ExecutionEngine{ID: c.ID},
			},
		}))
	}

	if _, _, err := m.AddInstanceGroups(ctx, c.ID, groups); err != nil {
		t.Fatal(err)
	}

	must(m.AddJobFlowSteps(ctx, c.ID, many))

	return []pagedList{
		{"ListClusters", 50, func(marker string) ([]string, string, error) {
			f := driver.ClusterFilter{States: map[string]bool{"WAITING": true, "RUNNING": true}}

			return keysOf(func(c *driver.Cluster) string { return c.ID })(m.ListClustersPage(ctx, f, marker))
		}, func(id string) error { return m.TerminateJobFlows(ctx, []string{id}) }},
		{"ListSteps", 50, func(marker string) ([]string, string, error) {
			return keysOf(func(s *driver.Step) string { return s.ID })(m.ListStepsPage(ctx, c.ID, driver.StepFilter{}, marker))
		}, nil},
		{"ListInstanceGroups", 50, func(marker string) ([]string, string, error) {
			return keysOf(func(g *driver.InstanceGroup) string { return g.ID })(m.ListInstanceGroupsPage(ctx, c.ID, marker))
		}, nil},
		{"ListInstances", 2000, func(marker string) ([]string, string, error) {
			return keysOf(func(i *driver.Instance) string { return i.ID })(m.ListInstancesPage(ctx, c.ID, driver.InstanceFilter{}, marker))
		}, nil},
		{"ListSecurityConfigurations", 50, func(marker string) ([]string, string, error) {
			return keysOf(func(c driver.SecurityConfigurationSummary) string { return c.Name })(m.ListSecurityConfigurationsPage(ctx, marker))
		}, func(name string) error { return m.DeleteSecurityConfiguration(ctx, name) }},
		{"ListStudios", 50, func(marker string) ([]string, string, error) {
			return keysOf(func(s *driver.Studio) string { return s.ID })(m.ListStudios(ctx, marker))
		}, func(id string) error { return m.DeleteStudio(ctx, id) }},
		{"ListStudioSessionMappings", 50, func(marker string) ([]string, string, error) {
			return keysOf(func(s *driver.StudioSessionMapping) string { return s.IdentityName })(
				m.ListStudioSessionMappings(ctx, driver.StudioSessionMappingFilter{Marker: marker}))
		}, func(name string) error { return m.DeleteStudioSessionMapping(ctx, mapping(studio.ID, name)) }},
		{"ListNotebookExecutions", 50, func(marker string) ([]string, string, error) {
			return keysOf(func(n *driver.NotebookExecution) string { return n.ID })(
				m.ListNotebookExecutions(ctx, driver.NotebookExecutionFilter{Marker: marker}))
		}, nil},
		{"ListReleaseLabels", 100, func(marker string) ([]string, string, error) {
			return m.ListReleaseLabels(ctx, driver.ReleaseLabelFilter{NextToken: marker})
		}, nil},
		{"ListSupportedInstanceTypes", 50, func(marker string) ([]string, string, error) {
			return keysOf(func(x driver.SupportedInstanceType) string { return x.Type })(
				m.ListSupportedInstanceTypes(ctx, "emr-7.1.0", marker))
		}, nil},
	}
}

func namedStudio(name string) *driver.CreateStudioInput {
	return &driver.CreateStudioInput{CreateStudioSettings: driver.CreateStudioSettings{
		Name: name, AuthMode: "SSO", VpcID: "vpc-1", SubnetIDs: []string{"subnet-1"}, ServiceRole: "r",
		WorkspaceSecurityGroupID: "sg-1", EngineSecurityGroupID: "sg-2", DefaultS3Location: "s3://b",
	}}
}

func mapping(studioID, name string) *driver.StudioSessionMappingInput {
	return &driver.StudioSessionMappingInput{
		StudioID: studioID, IdentityType: "USER", IdentityName: name, SessionPolicyArn: "arn:aws:iam::1:policy/p",
	}
}

// TestListPages: Go code gets the pages the server returns, a page starts after
// the entry its marker names even when that entry is gone, and a marker no page
// returned is refused.
func TestListPages(t *testing.T) {
	for _, l := range pagedLists(t) {
		t.Run(l.name, func(t *testing.T) {
			all := everyPage(t, l.keys)
			if seen := slices.Compact(slices.Sorted(slices.Values(all))); len(seen) != len(all) || len(all) <= l.size {
				t.Fatalf("%d entries, %d distinct, want more than %d", len(all), len(seen), l.size)
			}

			first, marker, err := l.keys("")
			if err != nil || len(first) != l.size || marker == "" {
				t.Fatalf("first page: %d entries, marker %q, %v", len(first), marker, err)
			}

			if l.remove != nil {
				if err := l.remove(first[l.size-1]); err != nil {
					t.Fatal(err)
				}
			}

			second, _, err := l.keys(marker)
			if err != nil || len(second) == 0 || !slices.Equal(second, all[l.size:l.size+len(second)]) {
				t.Errorf("second page: %v, %v, want the entries after %s", second, err, first[l.size-1])
			}

			if _, _, err := l.keys("nope"); !cerrors.IsInvalidArgument(err) || err.Error() == "" {
				t.Errorf("unknown marker: %v", err)
			}
		})
	}
}

// TestListInstanceFleetsMarker: a cluster has at most three fleets, so this list
// never fills a page.
func TestListInstanceFleetsMarker(t *testing.T) {
	m, _ := newMock(t, false)

	c, err := launchFleets(t, m, "emr-6.15.0", fleet("MASTER", 1, 0), fleet("CORE", 1, 0))
	if err != nil {
		t.Fatal(err)
	}

	if fleets, next, err := m.ListInstanceFleets(t.Context(), c.ID, ""); err != nil || len(fleets) != 2 || next != "" {
		t.Errorf("%d fleets, marker %q, %v", len(fleets), next, err)
	}

	if _, _, err := m.ListInstanceFleets(t.Context(), c.ID, "nope"); !cerrors.IsInvalidArgument(err) {
		t.Errorf("unknown marker: %v", err)
	}
}

func TestReleaseLabelsMaxResults(t *testing.T) {
	m, _ := newMock(t, false)

	page, next, err := m.ListReleaseLabels(t.Context(), driver.ReleaseLabelFilter{MaxResults: ptr(int32(5))})
	if err != nil || len(page) != 5 || next == "" {
		t.Errorf("5 labels: %v, %q, %v", page, next, err)
	}

	for _, n := range []int32{-1, 0, 101} {
		_, _, err := m.ListReleaseLabels(t.Context(), driver.ReleaseLabelFilter{MaxResults: &n})
		wantValidation(t, "MaxResults", err, "MaxResults must be between 1 and 100")
	}

	if page, _, err := m.ListReleaseLabels(t.Context(), driver.ReleaseLabelFilter{MaxResults: ptr(int32(100))}); err != nil || len(page) != 100 {
		t.Errorf("100 labels: %d, %v", len(page), err)
	}
}
