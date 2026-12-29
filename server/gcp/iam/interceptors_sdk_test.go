package iam_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	iamv1 "google.golang.org/api/iam/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestUndeleteRoleKeepsOperationName: a rule for UndeleteRole covers an undelete
// with and without an etag, and each is recorded under that name.
func TestUndeleteRoleKeepsOperationName(t *testing.T) {
	for name, withEtag := range map[string]bool{"without an etag": false, "with an etag": true} {
		t.Run(name, func(t *testing.T) {
			rec, inj := recorder.New(config.RealClock{}), inject.NewInjector()
			cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject), config.WithInterceptors(rec, inj))
			ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{IAM: cloud.IAM}))
			t.Cleanup(ts.Close)

			svc, err := iamv1.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
			if err != nil {
				t.Fatal(err)
			}

			createProjectRole(t, svc, testProject, "gone", "storage.buckets.get")

			roles, role := svc.Projects.Roles, "projects/"+testProject+"/roles/gone"
			if _, err = roles.Delete(role).Do(); err != nil {
				t.Fatal(err)
			}

			in := &iamv1.UndeleteRoleRequest{}

			if withEtag {
				got, err := roles.Get(role).Do()
				if err != nil {
					t.Fatal(err)
				}

				in.Etag = got.Etag
			}

			inj.Set(inject.Rule{Native: "iam", Operation: "UndeleteRole"},
				cerrors.New(cerrors.Unavailable, "injected fault"), inject.NewCountdown(1))

			_, err = roles.Undelete(role, in).Do()
			requireAPIError(t, err, http.StatusServiceUnavailable, "UNAVAILABLE")

			if _, err = roles.Undelete(role, in).Do(); err != nil {
				t.Fatal(err)
			}

			if calls := rec.CallsFor("iam", "UndeleteRole"); len(calls) != 2 {
				t.Errorf("recorded %+v, want two UndeleteRole", calls)
			}
		})
	}
}
