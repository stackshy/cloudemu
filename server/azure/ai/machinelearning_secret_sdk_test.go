package ai_test

import (
	"context"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/machinelearning/armmachinelearning/v4"
	"github.com/stretchr/testify/require"
)

// TestSDKMachineLearningCredentialReadHidesSecrets checks the #2220 read
// through armmachinelearning/v4. GET must decode, keep the non-secret
// discriminators, and leave the key out.
func TestSDKMachineLearningCredentialReadHidesSecrets(t *testing.T) {
	cf := newMLClientFactory(t)
	ctx := context.Background()

	poller, err := cf.NewWorkspacesClient().BeginCreateOrUpdate(ctx, rg, "ws1", armmachinelearning.Workspace{
		Location: to.Ptr("eastus"),
	}, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	const secret = "TOPSECRET"
	_, err = cf.NewWorkspaceConnectionsClient().Create(ctx, rg, "ws1", "cn", armmachinelearning.WorkspaceConnectionPropertiesV2BasicResource{
		Properties: &armmachinelearning.APIKeyAuthWorkspaceConnectionProperties{
			AuthType: to.Ptr(armmachinelearning.ConnectionAuthTypeAPIKey),
			Category: to.Ptr(armmachinelearning.ConnectionCategoryAPIKey),
			Target:   to.Ptr("https://x.test"),
			Credentials: &armmachinelearning.WorkspaceConnectionAPIKey{
				Key: to.Ptr(secret),
			},
		},
	}, nil)
	require.NoError(t, err)

	conn, err := cf.NewWorkspaceConnectionsClient().Get(ctx, rg, "ws1", "cn", nil)
	require.NoError(t, err)
	props, ok := conn.Properties.(*armmachinelearning.APIKeyAuthWorkspaceConnectionProperties)
	require.True(t, ok, "connection properties type %T", conn.Properties)
	require.NotNil(t, props.Target)
	require.Equal(t, "https://x.test", *props.Target)
	if props.Credentials != nil && props.Credentials.Key != nil {
		t.Fatal("SDK GET returned the connection key")
	}

	_, err = cf.NewDatastoresClient().CreateOrUpdate(ctx, rg, "ws1", "ds", armmachinelearning.Datastore{
		Properties: &armmachinelearning.AzureBlobDatastore{
			DatastoreType: to.Ptr(armmachinelearning.DatastoreTypeAzureBlob),
			AccountName:   to.Ptr("acct"),
			ContainerName: to.Ptr("data"),
			Credentials: &armmachinelearning.AccountKeyDatastoreCredentials{
				CredentialsType: to.Ptr(armmachinelearning.CredentialsTypeAccountKey),
				Secrets: &armmachinelearning.AccountKeyDatastoreSecrets{
					SecretsType: to.Ptr(armmachinelearning.SecretsTypeAccountKey),
					Key:         to.Ptr(secret),
				},
			},
		},
	}, nil)
	require.NoError(t, err)

	got, err := cf.NewDatastoresClient().Get(ctx, rg, "ws1", "ds", nil)
	require.NoError(t, err)
	blob, ok := got.Properties.(*armmachinelearning.AzureBlobDatastore)
	require.True(t, ok, "datastore properties type %T", got.Properties)
	creds, ok := blob.Credentials.(*armmachinelearning.AccountKeyDatastoreCredentials)
	require.True(t, ok, "credentials type %T", blob.Credentials)
	require.NotNil(t, creds.CredentialsType)
	require.Equal(t, armmachinelearning.CredentialsTypeAccountKey, *creds.CredentialsType)
	require.NotNil(t, creds.Secrets)
	require.NotNil(t, creds.Secrets.SecretsType)
	require.Equal(t, armmachinelearning.SecretsTypeAccountKey, *creds.Secrets.SecretsType)
	if creds.Secrets.Key != nil {
		t.Fatal("SDK GET returned the datastore key")
	}
}
