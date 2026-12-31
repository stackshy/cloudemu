package secretmanager_test

import (
	"net/http/httptest"
	"testing"

	"google.golang.org/api/option"
	sm "google.golang.org/api/secretmanager/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestGenerationMovesOnWireWrite: a secret, a version and a delete over the SDK
// move the generation, so the next save writes them; a get does not.
func TestGenerationMovesOnWireWrite(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{SecretManager: cloud.SecretManager}))
	t.Cleanup(ts.Close)

	svc, err := sm.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	secrets, name := svc.Projects.Secrets, testParent+"/secrets/s"

	err = snapshottest.MovesOnWrites(cloud.SecretManager,
		snapshottest.Call{Name: "Create", Do: func() error {
			_, err := secrets.Create(testParent, &sm.Secret{Replication: &sm.Replication{Automatic: &sm.Automatic{}}}).SecretId("s").Do()

			return err
		}},
		snapshottest.Call{Name: "Get", Do: func() error {
			_, err := secrets.Get(name).Do()

			return err
		}, Read: true},
		snapshottest.Call{Name: "AddVersion", Do: func() error {
			_, err := secrets.AddVersion(name, &sm.AddSecretVersionRequest{Payload: &sm.SecretPayload{Data: encode("v")}}).Do()

			return err
		}},
		snapshottest.Call{Name: "Delete", Do: func() error {
			_, err := secrets.Delete(name).Do()

			return err
		}},
	)
	if err != nil {
		t.Error(err)
	}
}
