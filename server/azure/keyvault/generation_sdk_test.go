package keyvault_test

import (
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestGenerationMovesOnWireWrite: a secret, a second version and a delete over
// the SDK move the generation, so the next save writes them; a get does not.
func TestGenerationMovesOnWireWrite(t *testing.T) {
	cloud := cloudemu.NewAzure()

	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{KeyVault: cloud.KeyVault}))
	t.Cleanup(ts.Close)

	client, err := azsecrets.NewClient(ts.URL+"/default", sdkconfig.AzureCredential(), &azsecrets.ClientOptions{
		ClientOptions:                        azcore.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
		DisableChallengeResourceVerification: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	set := func() error {
		_, err := client.SetSecret(t.Context(), "s", azsecrets.SetSecretParameters{Value: to.Ptr("v")}, nil)

		return err
	}

	err = snapshottest.MovesOnWrites(cloud.KeyVault,
		snapshottest.Call{Name: "SetSecret", Do: set},
		snapshottest.Call{Name: "GetSecret", Do: func() error {
			_, err := client.GetSecret(t.Context(), "s", "", nil)

			return err
		}, Read: true},
		snapshottest.Call{Name: "SetSecret again", Do: set},
		snapshottest.Call{Name: "DeleteSecret", Do: func() error {
			_, err := client.DeleteSecret(t.Context(), "s", nil)

			return err
		}},
	)
	if err != nil {
		t.Error(err)
	}
}
