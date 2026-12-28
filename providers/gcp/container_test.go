package gcp

import (
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestGuardContainersPerCloud: Resource Manager is the one service that says
// which projects exist and keeps one with a lien, and every service the provider
// runs answers through the
// project check. A service that keeps the resources of a project as a
// scope.Member needs a registration with Resource Manager first, or they outlive
// their project.
func TestGuardContainersPerCloud(t *testing.T) {
	p := New()

	containers, member := reflect.TypeFor[scope.Containers](), reflect.TypeFor[scope.Member]()

	if _, ok := any(p.ResourceManager).(scope.DeleteGuard); !ok {
		t.Error("Resource Manager does not consult the liens before it deletes a project")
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

		if f.Type().Implements(member) {
			t.Errorf("Provider.%s has Holds and Purge and nothing registers it with ResourceManager", name)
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
