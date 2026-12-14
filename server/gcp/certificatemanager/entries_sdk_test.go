package certificatemanager_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	certificatemanager "google.golang.org/api/certificatemanager/v1"
	"google.golang.org/api/googleapi"
)

func apiCode(err error) int {
	var gerr *googleapi.Error
	if errors.As(err, &gerr) {
		return gerr.Code
	}

	return 0
}

func requireFailedPrecondition(t *testing.T, err error, what string) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusBadRequest || !strings.Contains(gerr.Body, "FAILED_PRECONDITION") {
		t.Fatalf("%s = %v, want 400 FAILED_PRECONDITION", what, err)
	}
}

func setupMapWithCert(t *testing.T, svc *certificatemanager.Service, parent string) {
	t.Helper()

	if _, err := svc.Projects.Locations.CertificateMaps.Create(parent, &certificatemanager.CertificateMap{}).
		CertificateMapId("m").Do(); err != nil {
		t.Fatalf("CertificateMaps.Create: %v", err)
	}

	if _, err := svc.Projects.Locations.Certificates.Create(parent, &certificatemanager.Certificate{
		SelfManaged: &certificatemanager.SelfManagedCertificate{PemCertificate: "c", PemPrivateKey: "k"},
	}).CertificateId("c1").Do(); err != nil {
		t.Fatalf("Certificates.Create: %v", err)
	}
}

func TestSDKCertificateMapEntryLifecycle(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()
	parent := "projects/" + project + "/locations/global"
	mapName := parent + "/certificateMaps/m"
	certName := parent + "/certificates/c1"
	entries := svc.Projects.Locations.CertificateMaps.CertificateMapEntries

	setupMapWithCert(t, svc, parent)

	op, err := entries.Create(mapName, &certificatemanager.CertificateMapEntry{
		Hostname: "example.com", Certificates: []string{certName}, Labels: map[string]string{"a": "b"},
	}).CertificateMapEntryId("e1").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Create entry: %v", err)
	}

	if !op.Done {
		t.Fatalf("operation not done")
	}

	got, err := entries.Get(mapName + "/certificateMapEntries/e1").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get entry: %v", err)
	}

	if got.Name != mapName+"/certificateMapEntries/e1" || got.Hostname != "example.com" ||
		got.State != "ACTIVE" || got.CreateTime == "" || len(got.Certificates) != 1 || got.Labels["a"] != "b" {
		t.Fatalf("unexpected entry: %+v", got)
	}

	if _, err = entries.Create(mapName, &certificatemanager.CertificateMapEntry{
		Matcher: "PRIMARY", Certificates: []string{certName},
	}).CertificateMapEntryId("primary").Do(); err != nil {
		t.Fatalf("Create PRIMARY entry: %v", err)
	}

	list, err := entries.List(mapName).Context(ctx).Do()
	if err != nil || len(list.CertificateMapEntries) != 2 {
		t.Fatalf("List entries: %v %+v", err, list)
	}

	if _, err = entries.Patch(mapName+"/certificateMapEntries/e1", &certificatemanager.CertificateMapEntry{
		Labels: map[string]string{"a": "c"},
	}).UpdateMask("labels").Do(); err != nil {
		t.Fatalf("Patch entry: %v", err)
	}

	got, _ = entries.Get(mapName + "/certificateMapEntries/e1").Do()
	if got.Labels["a"] != "c" || got.Hostname != "example.com" {
		t.Fatalf("patch not applied or clobbered: %+v", got)
	}

	// A map with entries and a referenced certificate cannot be deleted.
	_, err = svc.Projects.Locations.CertificateMaps.Delete(mapName).Do()
	requireFailedPrecondition(t, err, "map delete")

	_, err = svc.Projects.Locations.Certificates.Delete(certName).Do()
	requireFailedPrecondition(t, err, "certificate delete")

	for _, id := range []string{"e1", "primary"} {
		if _, err = entries.Delete(mapName + "/certificateMapEntries/" + id).Do(); err != nil {
			t.Fatalf("Delete entry %s: %v", id, err)
		}
	}

	if _, err = entries.Get(mapName + "/certificateMapEntries/e1").Do(); apiCode(err) != http.StatusNotFound {
		t.Fatalf("get after delete = %v, want 404", err)
	}

	if _, err = svc.Projects.Locations.Certificates.Delete(certName).Do(); err != nil {
		t.Fatalf("Delete certificate after entries removed: %v", err)
	}

	if _, err = svc.Projects.Locations.CertificateMaps.Delete(mapName).Do(); err != nil {
		t.Fatalf("Delete map after entries removed: %v", err)
	}
}

func TestSDKCertificateMapEntryErrors(t *testing.T) {
	svc, project := newSDKClient(t)
	parent := "projects/" + project + "/locations/global"
	mapName := parent + "/certificateMaps/m"
	certName := parent + "/certificates/c1"
	entries := svc.Projects.Locations.CertificateMaps.CertificateMapEntries

	// Missing parent map: 404, not a Firestore fall-through.
	_, err := entries.Create(mapName, &certificatemanager.CertificateMapEntry{Hostname: "a.com", Certificates: []string{certName}}).
		CertificateMapEntryId("e").Do()
	if apiCode(err) != http.StatusNotFound {
		t.Fatalf("missing map = %v, want 404", err)
	}

	setupMapWithCert(t, svc, parent)

	create := func(id string, e *certificatemanager.CertificateMapEntry) error {
		_, cerr := entries.Create(mapName, e).CertificateMapEntryId(id).Do()
		return cerr
	}

	cases := []struct {
		name string
		id   string
		e    *certificatemanager.CertificateMapEntry
		want int
	}{
		{"hostname and matcher", "x1", &certificatemanager.CertificateMapEntry{Hostname: "a.com", Matcher: "PRIMARY", Certificates: []string{certName}}, 400},
		{"neither hostname nor matcher", "x2", &certificatemanager.CertificateMapEntry{Certificates: []string{certName}}, 400},
		{"no certificates", "x3", &certificatemanager.CertificateMapEntry{Hostname: "a.com"}, 400},
		{"bad certificate name", "x4", &certificatemanager.CertificateMapEntry{Hostname: "a.com", Certificates: []string{"nope"}}, 400},
		{"missing certificate", "x5", &certificatemanager.CertificateMapEntry{Hostname: "a.com", Certificates: []string{parent + "/certificates/zz"}}, 404},
		{"bad id", "BAD_ID", &certificatemanager.CertificateMapEntry{Hostname: "a.com", Certificates: []string{certName}}, 400},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := apiCode(create(tc.id, tc.e)); got != tc.want {
				t.Fatalf("code = %d, want %d", got, tc.want)
			}
		})
	}

	ok := &certificatemanager.CertificateMapEntry{Hostname: "a.com", Certificates: []string{certName}}
	if err = create("ok", ok); err != nil {
		t.Fatalf("create: %v", err)
	}

	if got := apiCode(create("ok", ok)); got != http.StatusConflict {
		t.Fatalf("duplicate id = %d, want 409", got)
	}

	if got := apiCode(create("ok2", ok)); got != http.StatusConflict {
		t.Fatalf("duplicate hostname = %d, want 409", got)
	}
}
