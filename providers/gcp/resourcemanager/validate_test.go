package resourcemanager

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

func TestRefusals(t *testing.T) {
	m := New(config.NewOptions(), nil)
	short := "abc"
	labels := map[string]string{}

	for i := range maxLabels + 1 {
		labels[string(rune('a'+i))] = "v"
	}

	create := func(in driver.CreateProjectInput) func() error {
		return func() error {
			_, err := m.CreateProject(t.Context(), &in)

			return err
		}
	}
	update := func(in driver.UpdateProjectInput) func() error {
		return func() error {
			_, err := m.UpdateProject(t.Context(), "proj-1", &in)

			return err
		}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "id", Call: create(driver.CreateProjectInput{ID: "Bad"}),
			Message: `project_id "Bad" is invalid: must be 6 to 30 lowercase letters, digits or hyphens, ` +
				"start with a letter and not end with a hyphen",
		},
		{
			Name: "name", Call: create(driver.CreateProjectInput{ID: "proj-1", Name: short}),
			Message: "name must be between 4 and 30 characters",
		},
		{
			Name: "parent", Call: create(driver.CreateProjectInput{ID: "proj-1", Parent: &driver.ResourceID{Type: "team", ID: "1"}}),
			Message: "invalid parent: type must be organization or folder with an id",
		},
		{
			Name: "labels", Call: create(driver.CreateProjectInput{ID: "proj-1", Labels: labels}),
			Message: "a project can have at most 64 labels",
		},
		{Name: "changed id", Call: update(driver.UpdateProjectInput{ID: "other"}), Message: "project_id is immutable"},
		{
			Name: "name outside the mask", Call: update(driver.UpdateProjectInput{Name: &short, Mask: []string{driver.FieldLabels}}),
			Message: "name must be between 4 and 30 characters",
		},
		{Name: "no destination", Message: "destinationParent is required", Call: func() error {
			_, err := m.MoveProject(t.Context(), "proj-1", driver.ResourceID{})

			return err
		}},
	})
}

func TestUpdateMask(t *testing.T) {
	m := New(config.NewOptions(), nil)
	if _, err := m.CreateProject(t.Context(), &driver.CreateProjectInput{ID: "proj-1"}); err != nil {
		t.Fatal(err)
	}

	name, labels := "renamed", map[string]string{"a": "b"}

	p, err := m.UpdateProject(t.Context(), "proj-1", &driver.UpdateProjectInput{
		Name: &name, Labels: &labels, Mask: []string{driver.FieldLabels},
	})
	if err != nil || p.Name != "proj-1" || p.Labels["a"] != "b" {
		t.Errorf("UpdateProject = %+v, %v; want only the labels changed", p, err)
	}
}
