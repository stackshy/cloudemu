package databricks_test

import (
	"context"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/service/settings"
	"github.com/databricks/databricks-sdk-go/service/workspace"
	"github.com/stretchr/testify/require"
)

func TestSDKSecretsSurviveRestorePerWorkspace(t *testing.T) {
	checkSurvivesRestore(t, func(ctx context.Context, w *databricks.WorkspaceClient) error {
		if err := w.Secrets.CreateScope(ctx, workspace.CreateScope{Scope: "s"}); err != nil {
			return err
		}

		if err := w.Secrets.PutSecret(ctx, workspace.PutSecret{Scope: "s", Key: "k", StringValue: "v"}); err != nil {
			return err
		}

		return w.Secrets.PutAcl(ctx, workspace.PutAcl{Scope: "s", Principal: "p", Permission: workspace.AclPermissionRead})
	}, func(ctx context.Context, w *databricks.WorkspaceClient) ([]any, error) {
		secrets, err := w.Secrets.ListSecretsAll(ctx, workspace.ListSecretsRequest{Scope: "s"})
		if err != nil {
			return nil, err
		}

		value, err := w.Secrets.GetSecret(ctx, workspace.GetSecretRequest{Scope: "s", Key: "k"})
		if err != nil {
			return nil, err
		}

		acls, err := w.Secrets.ListAclsAll(ctx, workspace.ListAclsRequest{Scope: "s"})

		return []any{secrets, value, acls}, err
	})
}

func TestSDKTokensSurviveRestorePerWorkspace(t *testing.T) {
	var id string

	restored, _ := checkSurvivesRestore(t, func(ctx context.Context, w *databricks.WorkspaceClient) error {
		made, err := w.Tokens.Create(ctx, settings.CreateTokenRequest{Comment: "c", LifetimeSeconds: 600})
		if err == nil {
			id = made.TokenInfo.TokenId
		}

		return err
	}, func(ctx context.Context, w *databricks.WorkspaceClient) ([]any, error) {
		tokens, err := w.Tokens.ListAll(ctx)

		return []any{tokens}, err
	})

	next, err := restored.Tokens.Create(context.Background(), settings.CreateTokenRequest{Comment: "next"})
	require.NoError(t, err)
	require.NotEqual(t, id, next.TokenInfo.TokenId)
}

func TestSDKGitCredentialsSurviveRestorePerWorkspace(t *testing.T) {
	var id int64

	restored, saved := checkSurvivesRestore(t, func(ctx context.Context, w *databricks.WorkspaceClient) error {
		made, err := w.GitCredentials.Create(ctx, workspace.CreateCredentialsRequest{
			GitProvider: "gitHub", GitUsername: "octocat", PersonalAccessToken: "ghp_never_saved",
		})
		if err == nil {
			id = made.CredentialId
		}

		return err
	}, func(ctx context.Context, w *databricks.WorkspaceClient) ([]any, error) {
		creds, err := w.GitCredentials.ListAll(ctx, workspace.ListCredentialsRequest{})

		return []any{creds}, err
	})

	require.NotContains(t, string(saved), "ghp_never_saved")

	next, err := restored.GitCredentials.Create(context.Background(), workspace.CreateCredentialsRequest{GitProvider: "gitLab"})
	require.NoError(t, err)
	require.NotEqual(t, id, next.CredentialId)
}
