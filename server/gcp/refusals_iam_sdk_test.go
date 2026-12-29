package gcp_test

import (
	"context"

	"google.golang.org/api/iam/v1"
	"google.golang.org/api/iamcredentials/v1"
	"google.golang.org/api/option"
)

const (
	credentialsAccount = "projects/-/serviceAccounts/signer@demo.iam.gserviceaccount.com"
	disabledAccount    = "projects/-/serviceAccounts/disabled@demo.iam.gserviceaccount.com"
)

// credentialAccounts makes the account signer and the disabled account disabled.
func credentialAccounts(s *iam.Service) error {
	for _, id := range []string{"signer", "disabled"} {
		if _, err := s.Projects.ServiceAccounts.Create("projects/demo", &iam.CreateServiceAccountRequest{AccountId: id}).Do(); err != nil {
			return err
		}
	}

	_, err := s.Projects.ServiceAccounts.Disable(disabledAccount, &iam.DisableServiceAccountRequest{}).Do()

	return err
}

// badCredentials asks for keys, signatures and tokens that IAM refuses.
func badCredentials() []refusal {
	iamCall := func(do func(*iam.Service) (any, error)) func(context.Context, option.ClientOption) error {
		return sdkCall(iam.NewService, do)
	}
	token := func(account, lifetime string, scopes ...string) func(context.Context, option.ClientOption) error {
		return sdkCall(iamcredentials.NewService, func(s *iamcredentials.Service) (any, error) {
			return s.Projects.ServiceAccounts.GenerateAccessToken(account, &iamcredentials.GenerateAccessTokenRequest{
				Lifetime: lifetime, Scope: scopes,
			}).Do()
		})
	}
	jwt := func(account, payload string) func(context.Context, option.ClientOption) error {
		return sdkCall(iamcredentials.NewService, func(s *iamcredentials.Service) (any, error) {
			return s.Projects.ServiceAccounts.SignJwt(account, &iamcredentials.SignJwtRequest{Payload: payload}).Do()
		})
	}
	key := func(req *iam.CreateServiceAccountKeyRequest) func(context.Context, option.ClientOption) error {
		return iamCall(func(s *iam.Service) (any, error) {
			return s.Projects.ServiceAccounts.Keys.Create(credentialsAccount, req).Do()
		})
	}

	return []refusal{
		{"iam key file type", iamCall(func(s *iam.Service) (any, error) {
			if err := credentialAccounts(s); err != nil {
				return nil, err
			}

			return s.Projects.ServiceAccounts.Keys.Create(credentialsAccount, &iam.CreateServiceAccountKeyRequest{PrivateKeyType: "BAD"}).Do()
		})},
		{"iam key algorithm", key(&iam.CreateServiceAccountKeyRequest{KeyAlgorithm: "BAD"})},
		{"iam missing key", iamCall(func(s *iam.Service) (any, error) {
			return s.Projects.ServiceAccounts.Keys.Get(credentialsAccount + "/keys/none").Do()
		})},
		{"iam key types", iamCall(func(s *iam.Service) (any, error) {
			return s.Projects.ServiceAccounts.Keys.List(credentialsAccount).KeyTypes("USER_MANAGED", "USER_MANAGED").Do()
		})},
		{"iam disable a Google-managed key", iamCall(func(s *iam.Service) (any, error) {
			if _, err := s.Projects.ServiceAccounts.SignBlob(credentialsAccount, &iam.SignBlobRequest{BytesToSign: "YQ=="}).Do(); err != nil {
				return nil, err
			}

			keys, err := s.Projects.ServiceAccounts.Keys.List(credentialsAccount).KeyTypes("SYSTEM_MANAGED").Do()
			if err != nil {
				return nil, err
			}

			return s.Projects.ServiceAccounts.Keys.Disable(keys.Keys[0].Name, &iam.DisableServiceAccountKeyRequest{}).Do()
		})},
		{"iam sign with a disabled account", iamCall(func(s *iam.Service) (any, error) {
			return s.Projects.ServiceAccounts.SignBlob(disabledAccount, &iam.SignBlobRequest{BytesToSign: "YQ=="}).Do()
		})},
		{"iam jwt payload", jwt(credentialsAccount, "[]")},
		{"iam jwt exp", jwt(credentialsAccount, `{"exp":"soon"}`)},
		{"iam jwt expired", jwt(credentialsAccount, `{"exp":1}`)},
		{"iam jwt of a disabled account", jwt(disabledAccount, `{}`)},
		{"iam token lifetime", token(credentialsAccount, "7200s", "s")},
		{"iam token without a scope", token(credentialsAccount, "")},
		{"iam token of a disabled account", token(disabledAccount, "", "s")},
		{"iam token of a missing account", token("projects/-/serviceAccounts/none@demo.iam.gserviceaccount.com", "", "s")},
	}
}
