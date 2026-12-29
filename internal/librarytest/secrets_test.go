package librarytest

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Integration Tests: Secrets (AWS SecretsManager, Azure KeyVault, GCP SecretManager)
func TestAWSSecretsManagerOperations(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()
	testSecretsWithDriver(t, ctx, p.SecretsManager)
}

func TestAzureKeyVaultOperations(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()
	testSecretsWithDriver(t, ctx, p.KeyVault)
}

func TestGCPSecretManagerOperations(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	testSecretsWithDriver(t, ctx, p.SecretManager)
}

func testSecretsWithDriver(t *testing.T, ctx context.Context, d secretsdriver.Secrets) {
	t.Helper()

	// Create secret
	info, err := d.CreateSecret(ctx, secretsdriver.SecretConfig{
		Name:        "db-password",
		Description: "Database password",
		Tags:        map[string]string{"env": "production"},
	}, []byte("s3cret-v1"))
	if err != nil {
		t.Fatalf("CreateSecret: %v", err)
	}
	if info.Name != "db-password" {
		t.Errorf("expected name 'db-password', got %q", info.Name)
	}
	if info.ResourceID == "" {
		t.Error("expected non-empty ResourceID")
	}

	// Get secret
	got, err := d.GetSecret(ctx, "db-password")
	if err != nil {
		t.Fatalf("GetSecret: %v", err)
	}
	if got.Name != "db-password" {
		t.Errorf("expected 'db-password', got %q", got.Name)
	}

	// Get secret value
	ver, err := d.GetSecretValue(ctx, "db-password", "")
	if err != nil {
		t.Fatalf("GetSecretValue: %v", err)
	}
	if string(ver.Value) != "s3cret-v1" {
		t.Errorf("expected 's3cret-v1', got %q", string(ver.Value))
	}

	// Put new version
	ver2, err := d.PutSecretValue(ctx, "db-password", []byte("s3cret-v2"))
	if err != nil {
		t.Fatalf("PutSecretValue: %v", err)
	}
	if !ver2.Current {
		t.Error("expected new version to be current")
	}

	// Verify new version is returned as current
	latest, err := d.GetSecretValue(ctx, "db-password", "")
	if err != nil {
		t.Fatalf("GetSecretValue (latest): %v", err)
	}
	if string(latest.Value) != "s3cret-v2" {
		t.Errorf("expected 's3cret-v2', got %q", string(latest.Value))
	}

	// List versions
	versions, err := d.ListSecretVersions(ctx, "db-password")
	if err != nil {
		t.Fatalf("ListSecretVersions: %v", err)
	}
	if len(versions) != 2 {
		t.Errorf("expected 2 versions, got %d", len(versions))
	}

	// List secrets
	secrets, err := d.ListSecrets(ctx)
	if err != nil {
		t.Fatalf("ListSecrets: %v", err)
	}
	if len(secrets) != 1 {
		t.Errorf("expected 1 secret, got %d", len(secrets))
	}

	// Delete secret (soft-delete)
	if err := d.DeleteSecret(ctx, "db-password"); err != nil {
		t.Fatalf("DeleteSecret: %v", err)
	}

	// Verify deleted secret is not accessible
	_, err = d.GetSecret(ctx, "db-password")
	if err == nil {
		t.Error("expected error getting deleted secret")
	}

	// Verify not found for non-existent
	_, err = d.GetSecret(ctx, "does-not-exist")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound, got %v", err)
	}
}
