package iam_test

import (
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"testing"

	iamv1 "google.golang.org/api/iam/v1"
)

// roleWithSpecialEtag creates custom roles until one has an etag with + or /,
// the characters the two base64 alphabets spell differently.
func roleWithSpecialEtag(t *testing.T, svc *iamv1.Service) *iamv1.Role {
	t.Helper()

	for i := range 200 {
		role, err := svc.Projects.Roles.Create("projects/"+testProject, &iamv1.CreateRoleRequest{
			RoleId: "etagRole" + strconv.Itoa(i),
			Role:   &iamv1.Role{Title: "before", IncludedPermissions: []string{"compute.instances.get"}, Stage: "GA"},
		}).Do()
		if err != nil {
			t.Fatalf("create role: %v", err)
		}

		if strings.ContainsAny(role.Etag, "+/") {
			return role
		}
	}

	t.Fatal("no role got an etag with + or /")

	return nil
}

// urlSafe re-encodes an etag the way gcloud sends it back.
func urlSafe(t *testing.T, etag string) string {
	t.Helper()

	raw, err := base64.StdEncoding.DecodeString(etag)
	if err != nil {
		t.Fatalf("etag %q is not base64: %v", etag, err)
	}

	return base64.URLEncoding.EncodeToString(raw)
}

// TestRoleEtagAcceptsBothAlphabets: a role etag is a bytes field, so a client
// may send the one it read in standard or URL-safe base64.
func TestRoleEtagAcceptsBothAlphabets(t *testing.T) {
	for name, encode := range map[string]func(*testing.T, string) string{
		"standard": func(_ *testing.T, etag string) string { return etag },
		"url-safe": urlSafe,
	} {
		t.Run(name+"/patch", func(t *testing.T) {
			svc := newSDKService(t)
			role := roleWithSpecialEtag(t, svc)

			got, err := svc.Projects.Roles.Patch(role.Name, &iamv1.Role{Title: "after", Etag: encode(t, role.Etag)}).
				UpdateMask("title").Do()
			if err != nil || got.Title != "after" {
				t.Fatalf("patch with the etag read (%s): %+v, %v", role.Etag, got, err)
			}

			_, err = svc.Projects.Roles.Patch(role.Name, &iamv1.Role{Title: "late", Etag: encode(t, role.Etag)}).
				UpdateMask("title").Do()
			requireAPIError(t, err, http.StatusConflict, "ABORTED")

			_, err = svc.Projects.Roles.Delete(role.Name).Etag(encode(t, role.Etag)).Do()
			requireAPIError(t, err, http.StatusConflict, "ABORTED")
		})

		t.Run(name+"/delete-undelete", func(t *testing.T) {
			svc := newSDKService(t)
			role := roleWithSpecialEtag(t, svc)

			if _, err := svc.Projects.Roles.Delete(role.Name).Etag(encode(t, role.Etag)).Do(); err != nil {
				t.Fatalf("delete with the etag read (%s): %v", role.Etag, err)
			}

			if _, err := svc.Projects.Roles.Undelete(role.Name, &iamv1.UndeleteRoleRequest{Etag: encode(t, role.Etag)}).Do(); err != nil {
				t.Fatalf("undelete with the etag read (%s): %v", role.Etag, err)
			}
		})
	}
}
