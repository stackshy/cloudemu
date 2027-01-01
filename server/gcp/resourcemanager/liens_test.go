package resourcemanager_test

import (
	"net/http"
	"testing"

	crm1 "google.golang.org/api/cloudresourcemanager/v1"
	crm3 "google.golang.org/api/cloudresourcemanager/v3"
)

// TestLienLifecycle: a lien made with the v1 client blocks the project delete
// of both API versions until it is deleted.
func TestLienLifecycle(t *testing.T) {
	s3, s1 := newV3(t)
	ctx := t.Context()

	if _, err := s3.Projects.Create(&crm3.Project{ProjectId: "lien-proj"}).Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	p, err := s1.Projects.Get("lien-proj").Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	var names []string

	for range 2 {
		l, err := s1.Liens.Create(&crm1.Lien{
			Parent: "projects/lien-proj", Restrictions: []string{"resourcemanager.projects.delete"}, Reason: "keep", Origin: "sdk",
		}).Context(ctx).Do()
		if err != nil {
			t.Fatalf("create: %v", err)
		}

		names = append(names, l.Name)
	}

	got, err := s1.Liens.Get(names[0]).Context(ctx).Do()
	if err != nil || got.Reason != "keep" || got.Origin != "sdk" || got.CreateTime == "" || len(got.Restrictions) != 1 {
		t.Errorf("get = %+v, %v", got, err)
	}

	page, err := s1.Liens.List().Parent("projects/lien-proj").PageSize(1).Context(ctx).Do()
	if err != nil || len(page.Liens) != 1 || page.NextPageToken == "" {
		t.Fatalf("first page = %+v, %v", page, err)
	}

	v3Page, err := s3.Liens.List().Parent("projects/lien-proj").PageToken(page.NextPageToken).Context(ctx).Do()
	if err != nil || len(v3Page.Liens) != 1 || v3Page.NextPageToken != "" || v3Page.Liens[0].Name == page.Liens[0].Name {
		t.Fatalf("second page = %+v, %v", v3Page, err)
	}

	if _, err := s1.Projects.Delete("lien-proj").Context(ctx).Do(); apiCode(err) != http.StatusBadRequest {
		t.Errorf("v1 delete with a lien = %v, want 400", err)
	}

	if _, err := s3.Projects.Delete("projects/lien-proj").Context(ctx).Do(); apiCode(err) != http.StatusBadRequest {
		t.Errorf("v3 delete with a lien = %v, want 400", err)
	}

	for _, n := range names {
		if _, err := s1.Liens.Delete(n).Context(ctx).Do(); err != nil {
			t.Fatalf("delete %s: %v", n, err)
		}
	}

	if _, err := s1.Liens.Get(names[0]).Context(ctx).Do(); apiCode(err) != http.StatusNotFound {
		t.Errorf("get after delete = %v, want 404", err)
	}

	if _, err := s1.Projects.Delete("lien-proj").Context(ctx).Do(); err != nil {
		t.Errorf("delete project %d without a lien: %v", p.ProjectNumber, err)
	}
}

func TestLienErrors(t *testing.T) {
	_, s1 := newV3(t)
	ctx := t.Context()

	for name, tc := range map[string]struct {
		lien *crm1.Lien
		want int
	}{
		"no restrictions": {&crm1.Lien{Parent: "projects/cloudemu-local"}, http.StatusBadRequest},
		"unknown project": {
			&crm1.Lien{Parent: "projects/nobody-made", Restrictions: []string{"resourcemanager.projects.delete"}}, http.StatusForbidden,
		},
	} {
		if _, err := s1.Liens.Create(tc.lien).Context(ctx).Do(); apiCode(err) != tc.want {
			t.Errorf("%s: %v, want %d", name, err, tc.want)
		}
	}

	if _, err := s1.Liens.List().Context(ctx).Do(); apiCode(err) != http.StatusBadRequest {
		t.Errorf("list without a parent = %v, want 400", err)
	}
}
