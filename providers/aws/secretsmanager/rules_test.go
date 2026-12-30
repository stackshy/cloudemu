package secretsmanager

import (
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const publicPolicy = `{"Statement":[{"Effect":"Allow","Principal":"*","Action":"secretsmanager:GetSecretValue","Resource":"*"}]}`

func TestRequestRules(t *testing.T) {
	m, ctx := newTestMock(), t.Context()

	const invalidName = "Invalid name. Use 1-512 characters: letters, digits, and /_+=.@-."

	create := func(name string) func() error {
		return func() error {
			_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: name}, []byte("v"))

			return err
		}
	}
	password := func(cfg driver.PasswordConfig) func() error {
		return func() error {
			_, err := m.GetRandomPassword(ctx, cfg)

			return err
		}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "empty name", Reason: "ValidationException", Message: invalidName, Call: create("")},
		{Name: "name", Reason: "ValidationException", Message: invalidName, Call: create("a!b")},
		{Name: "long name", Reason: "ValidationException", Message: invalidName, Call: create(strings.Repeat("n", 513))},
		{Name: "no value", Message: "You must provide a value for either SecretString or SecretBinary", Call: func() error {
			_, err := m.PutSecretValue(ctx, "none", nil)

			return err
		}},
		{Name: "password length", Message: "PasswordLength must be between 1 and 4096", Call: password(driver.PasswordConfig{Length: 4097})},
		{Name: "password length negative", Message: "PasswordLength must be between 1 and 4096", Call: password(driver.PasswordConfig{Length: -5})},
		{Name: "password too short", Message: "PasswordLength too short to include one of each required character type",
			Call: password(driver.PasswordConfig{Length: 2, RequireEachIncludedType: true})},
		{Name: "password characters", Message: "no characters available to generate password", Call: password(driver.PasswordConfig{
			ExcludeLowercase: true, ExcludeUppercase: true, ExcludeNumbers: true, ExcludePunctuation: true,
		})},
		{Name: "policy", Reason: "MalformedPolicyDocumentException", Message: "the resource policy is not valid JSON", Call: func() error {
			_, err := m.PutResourcePolicy(ctx, "none", "{")

			return err
		}},
		{Name: "public policy", Reason: "PublicPolicyException", Message: "the resource policy grants broad access and BlockPublicPolicy is set",
			Call: func() error {
				_, err := m.PutResourcePolicyBlockingPublic(ctx, "none", publicPolicy)

				return err
			}},
	})
}

// TestServiceSecretName proves that an AWS service can use the names a caller
// cannot.
func TestServiceSecretName(t *testing.T) {
	m := newTestMock()

	if _, err := m.CreateSecret(t.Context(), driver.SecretConfig{Name: "events!connection/c", OwningService: "events"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestValidateResourcePolicy(t *testing.T) {
	m := newTestMock()

	for policy, want := range map[string]string{"{": "SYNTAX", publicPolicy: "PUBLIC_ACCESS", "{}": ""} {
		found, err := m.ValidateResourcePolicy(t.Context(), policy)
		if err != nil {
			t.Fatal(err)
		}

		got := ""
		if len(found) > 0 {
			got = found[0].CheckName
		}

		if got != want {
			t.Errorf("%s: check = %q, want %q", policy, got, want)
		}
	}
}
