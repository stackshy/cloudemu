package gcp

import (
	"reflect"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// TestGuardContainersPerCloud: Resource Manager is the one service that says
// which projects exist and keeps one with a lien, and every service the provider
// runs answers through the
// project check. A service that keeps the resources of a project is
// a scope.Purger that Resource Manager runs when the project is purged.
func TestGuardContainersPerCloud(t *testing.T) {
	p := New()

	containers, purger := reflect.TypeFor[scope.Containers](), reflect.TypeFor[scope.Purger]()

	members := map[any]bool{}
	for _, s := range p.projectMembers() {
		members[s] = true
	}

	if _, ok := any(p.ResourceManager).(scope.DeleteGuard); !ok {
		t.Error("Resource Manager does not consult the liens before it deletes a project")
	}

	// The services without a Purge, and why.
	const noProject = "its records name no project (D3-def-gcp-unscoped-services)"

	unscoped := map[string]string{
		"AlloyDB": noProject, "ArtifactRegistry": noProject, "CloudRun": noProject, "CloudSQL": noProject,
		"FCM": noProject, "GKE": noProject, "Memorystore": noProject,
		"AccessContextManager": "its policies belong to an organization",
		"OAuth":                "a token belongs to a caller",
		"Operations":           "a finished operation outlives what it changed",
		"ResourceManager":      "it keeps the project",
	}

	v := reflect.ValueOf(p).Elem()
	for i := range v.NumField() {
		f, name := v.Field(i), v.Type().Field(i).Name
		if !v.Type().Field(i).IsExported() || f.Kind() != reflect.Pointer || f.IsNil() {
			continue
		}

		if owner := f.Type().Implements(containers); owner != (name == "ResourceManager") {
			t.Errorf("Provider.%s holds project states: %v; only ResourceManager does", name, owner)
		}

		if _, stateful := v.Type().Field(i).Tag.Lookup("snapshot"); !stateful || unscoped[name] != "" {
			continue
		}

		if !f.Type().Implements(purger) || !members[f.Elem().FieldByName("Mock").Interface()] {
			t.Errorf("Provider.%s keeps its resources after their project is purged: give it a Purge and list it in projectMembers", name)
		}
	}
}

// TestProjectCheck: a library call that names a project gets the answer of the
// project's state. One that names none, or all of them, goes on.
func TestProjectCheck(t *testing.T) {
	p := New(config.WithProjectID("own"), config.WithGCPProjects("extra"))
	ctx := t.Context()

	if _, err := p.ResourceManager.CreateProject(ctx, &driver.CreateProjectInput{ID: "proj-1"}); err != nil {
		t.Fatal(err)
	}

	create := func(project, topic string) error {
		in := ctx
		if project != "" {
			in = scope.WithProject(ctx, project)
		}

		_, err := p.PubSub.CreateQueue(in, mqdriver.QueueConfig{Name: topic})

		return err
	}

	for i, project := range []string{"", "own", "extra", "proj-1"} {
		if err := create(project, "topic-"+string(rune('a'+i))); err != nil {
			t.Errorf("topic in project %q: %v", project, err)
		}
	}

	if _, err := p.ResourceManager.DeleteProject(ctx, "proj-1"); err != nil {
		t.Fatal(err)
	}

	for project, reason := range map[string]string{
		"never-created": driver.ReasonProjectNotFound, "proj-1": driver.ReasonProjectPendingDeletion,
	} {
		if err := create(project, "refused"); cerrors.ReasonOf(err) != reason {
			t.Errorf("topic in project %s = %v, want reason %s", project, err, reason)
		}
	}

	if _, err := p.PubSub.ListQueues(scope.AllProjects(ctx), ""); err != nil {
		t.Errorf("list over all projects: %v", err)
	}
}

// TestProjectResourcesPurged: 30 days after its delete a project loses what the
// services keep in it, and another project keeps the same.
func TestProjectResourcesPurged(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))
	p := New(config.WithClock(fc), config.WithProjectID("own"))

	if _, err := p.ResourceManager.CreateProject(t.Context(), &driver.CreateProjectInput{ID: "proj-1"}); err != nil {
		t.Fatal(err)
	}

	for _, project := range []string{"proj-1", "own"} {
		ctx := scope.WithProject(t.Context(), project)

		_, err := p.PubSub.CreateQueue(ctx, mqdriver.QueueConfig{Name: "topic"})
		must(t, err)

		_, err = p.GCE.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "debian-12", InstanceType: "e2-micro"}, 1)
		must(t, err)

		_, err = p.SecretManager.CreateSecret(ctx, secretsdriver.SecretConfig{Name: "secret"}, []byte("v"))
		must(t, err)
	}

	count := func(project string) (n int) {
		ctx := scope.WithProject(t.Context(), project)

		topics, err := p.PubSub.Mock.ListQueues(ctx, "")
		must(t, err)

		instances, err := p.GCE.Mock.DescribeInstances(ctx, nil, nil)
		must(t, err)

		for i := range instances {
			if scope.FromPath(instances[i].ID) == project {
				n++
			}
		}

		secrets, err := p.SecretManager.Mock.ListSecrets(ctx)
		must(t, err)

		networks, err := p.VPC.Mock.DescribeVPCs(ctx, nil)
		must(t, err)

		return n + len(topics) + len(secrets) + len(networks)
	}

	before := count("own")
	if got := count("proj-1"); got != before {
		t.Fatalf("proj-1 has %d resources, own %d", got, before)
	}

	_, err := p.ResourceManager.DeleteProject(t.Context(), "proj-1")
	must(t, err)

	tick := func() {
		for _, s := range p.Tickables() {
			s.Tick(t.Context(), fc.Now())
		}
	}

	tick()

	if got := count("proj-1"); got != before {
		t.Errorf("a project pending deletion has %d resources, want all %d", got, before)
	}

	fc.Advance(31 * 24 * time.Hour)
	tick()

	if got := count("proj-1"); got != 0 {
		t.Errorf("a purged project still has %d resources", got)
	}

	if got := count("own"); got != before {
		t.Errorf("the other project has %d resources, want %d", got, before)
	}
}

func must(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}
