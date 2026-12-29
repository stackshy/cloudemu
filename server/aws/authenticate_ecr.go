package aws

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/aws/ecr"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// ecrAuthenticator checks the Basic credential docker sends to an ECR registry:
// the user AWS with a password GetAuthorizationToken issued. The request then
// runs as the caller that asked for the token.
type ecrAuthenticator struct {
	iam       iamdriver.IAM
	accountID string
	registry  func(context.Context) crdriver.ContainerRegistry
}

func newECRAuthenticator(d *Drivers, regions *RegionSet) ecrAuthenticator {
	home := d.ECR

	return ecrAuthenticator{
		iam: d.authorizer(), accountID: serverScope(d).AccountID,
		registry: func(ctx context.Context) crdriver.ContainerRegistry {
			if e := regions.entryOf(ctx); e != nil && e.Provider != nil {
				return e.Provider.ECR
			}

			return home
		},
	}
}

// Scope implements server.Authenticator. A token carries no limit of its own.
func (ecrAuthenticator) Scope(*http.Request, *server.Call) error { return nil }

// Authenticate implements server.Authenticator.
func (a ecrAuthenticator) Authenticate(r *http.Request, _ *server.Call) (context.Context, error) {
	ctx := r.Context()

	user, password, ok := r.BasicAuth()
	if !ok || user != ecr.TokenUser {
		return nil, errRegistryLogin()
	}

	creds, ok := a.registry(ctx).(crdriver.RegistryCredentials)
	if !ok {
		return nil, errRegistryLogin()
	}

	holder, err := creds.AuthenticateToken(ctx, password)
	if cerrors.IsFailedPrecondition(err) {
		return nil, cerrors.New(cerrors.Unauthenticated, cerrors.Message(err))
	}

	if err != nil || !a.exists(ctx, &holder) {
		return nil, errRegistryLogin()
	}

	kind := iamdriver.SessionKind(holder.SessionKind)
	principal := authctx.Principal{
		AccessKeyID: holder.AccessKeyID, UserName: holder.PolicyEntity, ARN: holder.ARN, UserID: holder.UserID, AccountID: a.accountID,
		Session: holder.SessionKind,
	}

	ctx = context.WithValue(authctx.WithPrincipal(ctx, principal), sessionKindKey{}, kind)

	return authctx.WithCaller(ctx, callerOf(&principal, kind)), nil
}

// exists reports whether the IAM user or role the holder's rights come from is
// still there. A user made again under the same name is another user.
func (a ecrAuthenticator) exists(ctx context.Context, h *crdriver.TokenHolder) bool {
	if h.PolicyEntity == "" || a.iam == nil {
		return h.PolicyEntity == "" && h.ARN != ""
	}

	if iamdriver.SessionKind(h.SessionKind) == iamdriver.SessionRole {
		_, err := a.iam.GetRole(ctx, h.PolicyEntity)

		return err == nil
	}

	user, err := a.iam.GetUser(ctx, h.PolicyEntity)

	return err == nil && (h.SessionKind != "" || h.UserID == "" || user.ID == h.UserID)
}

func errRegistryLogin() error {
	return cerrors.New(cerrors.Unauthenticated, "Not Authorized")
}
