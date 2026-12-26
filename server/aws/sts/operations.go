package sts

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/awsidentity"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// defaultSessionName is the RoleSessionName baked into assumed-role responses
// when the request omits one.
const defaultSessionName = "cloudemu-session"

// sessionDuration is the lifetime baked into synthetic temporary credentials.
// Real STS defaults to 1h for AssumeRole and 12h for GetSessionToken; a fixed
// value in the future is all any SDK requires.
const sessionDuration = time.Hour

// getCallerIdentity reports the configured account and the caller identity
// resolved from the request's presented credentials (see
// Handler.resolveCallerIdentity), reflecting an IAM user's own access key, an
// assumed-role/federated session this handler minted, or (failing those) a
// synthetic identity derived from the presented access key id so distinct
// callers are not all collapsed onto one fake identity.
func (h *Handler) getCallerIdentity(w http.ResponseWriter, r *http.Request) {
	id := h.resolveCallerIdentity(r)

	awsquery.WriteXMLResponse(w, getCallerIdentityResponse{
		Xmlns: Namespace,
		Result: getCallerIdentityResult{
			Account: h.accountID,
			Arn:     id.ARN,
			UserID:  id.UserID,
		},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// resolveCallerIdentity returns the caller of r as the shared identity
// resolver sees it. See awsidentity.Resolver.Resolve for the order.
func (h *Handler) resolveCallerIdentity(r *http.Request) awsidentity.Identity {
	return h.identities.Resolve(r)
}

// assumeRole returns synthetic temporary credentials and an AssumedRoleUser
// derived from the requested RoleArn and RoleSessionName. When IAM is wired,
// RoleArn must be the ARN of an existing role and its trust policy must allow
// the caller (see trustAllows); otherwise AWS returns AccessDenied (403).
func (h *Handler) assumeRole(w http.ResponseWriter, r *http.Request) {
	roleArn := r.Form.Get("RoleArn")
	sessionName := r.Form.Get("RoleSessionName")

	if sessionName == "" {
		sessionName = defaultSessionName
	}

	// The assumed-role ARN AWS returns is
	//   arn:aws:sts::{account}:assumed-role/{role-name}/{session-name}
	// where role-name is the last path segment of the requested RoleArn.
	roleName := roleNameFromArn(roleArn)

	if !h.trustAllows(r, roleArn, roleName) {
		// Real STS returns AccessDenied (403) both when the trust policy denies
		// the caller and when the role does not exist (it does not disclose which).
		awsquery.WriteQueryError(w, Namespace, http.StatusForbidden, "AccessDenied", assumeDeniedMessage(r, roleArn))

		return
	}

	assumedArn := "arn:aws:sts::" + h.accountID + ":assumed-role/" + roleName + "/" + sessionName
	assumedRoleID := h.assumedRoleID(r, roleArn, roleName, sessionName)

	creds, ok := h.mintCredentials(w, durationFromForm(r), awsidentity.Identity{ARN: assumedArn, UserID: assumedRoleID},
		roleOwner(roleName))
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, assumeRoleResponse{
		Xmlns: Namespace,
		Result: assumeRoleResult{
			Credentials: creds,
			AssumedRoleUser: assumedRoleUser{
				AssumedRoleID: assumedRoleID,
				Arn:           assumedArn,
			},
		},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// assumedRoleIDPrefix is the synthetic AssumedRoleId prefix (real STS uses the
// role's unique "AROA..." id) reported by an AssumeRole-family operation when
// the role is not known to the IAM driver, and used to derive the identity a
// minted session is recorded under for GetCallerIdentity.
const assumedRoleIDPrefix = "AROACLOUDEMU0000000000"

// assumedRoleID is the AssumedRoleId of a session of the role roleArn names:
// "<role id>:<session name>", where the role id is the role's unique id as
// IAM reports it (RoleId), as real STS returns it. When no IAM driver is wired
// or the role is unknown it falls back to assumedRoleIDPrefix.
func (h *Handler) assumedRoleID(r *http.Request, roleArn, roleName, sessionName string) string {
	prefix := assumedRoleIDPrefix

	if role, ok := h.requestedRole(r, roleArn, roleName); ok && role.ID != "" {
		prefix = role.ID
	}

	return prefix + ":" + sessionName
}

// trustAllows reports whether the caller may assume the role RoleArn names.
//
// Under EnforceAuth the gate has authenticated the caller and recorded its
// identity decisions, and callerTrusted decides with the real caller.
//
// Otherwise the caller is unknown. With no trust evaluator wired AssumeRole
// stays permissive (standalone init-creds behavior). With one wired, RoleArn
// must be an existing role's ARN, and the trust policy is evaluated for the
// account root, as it always has been.
func (h *Handler) trustAllows(r *http.Request, roleArn, roleName string) bool {
	if ev, enforced := awsauthz.EvaluationFrom(r.Context()); enforced {
		return h.callerTrusted(r, &ev, roleArn, roleName)
	}

	if h.trust == nil {
		return true
	}

	if _, ok := h.requestedRole(r, roleArn, roleName); !ok {
		return false
	}

	callerPrincipal := "arn:aws:iam::" + h.accountID + ":root"
	_, allowed := h.trust.EvaluateAssumeRoleTrust(r.Context(), roleName, callerPrincipal)

	return allowed
}

// assumeRoleWithWebIdentity mirrors AssumeRole but is fed by an OIDC/WebIdentity
// token (the flow EKS IRSA uses). cloudemu does not validate the token; it
// echoes a synthetic subject/provider derived from the request.
func (h *Handler) assumeRoleWithWebIdentity(w http.ResponseWriter, r *http.Request) {
	if refusedUnderEnforceAuth(w, r, actionAssumeRoleWithWebIdentity,
		"web identity tokens are validated against a registered OIDC provider") {
		return
	}

	sessionName := r.Form.Get("RoleSessionName")
	if sessionName == "" {
		sessionName = defaultSessionName
	}

	roleName := roleNameFromArn(r.Form.Get("RoleArn"))
	assumedArn := "arn:aws:sts::" + h.accountID + ":assumed-role/" + roleName + "/" + sessionName

	provider := r.Form.Get("ProviderId")
	if provider == "" {
		provider = "cloudemu.local"
	}

	assumedRoleID := h.assumedRoleID(r, r.Form.Get("RoleArn"), roleName, sessionName)

	creds, ok := h.mintCredentials(w, durationFromForm(r), awsidentity.Identity{ARN: assumedArn, UserID: assumedRoleID},
		roleOwner(roleName))
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, assumeRoleWithWebIdentityResponse{
		Xmlns: Namespace,
		Result: assumeRoleWithWebIdentityResult{
			Credentials: creds,
			AssumedRoleUser: assumedRoleUser{
				AssumedRoleID: assumedRoleID,
				Arn:           assumedArn,
			},
			SubjectFromWebIdentityToken: "cloudemu-web-identity-subject",
			Provider:                    provider,
			Audience:                    "sts.amazonaws.com",
		},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// assumeRoleWithSAML mirrors AssumeRole but is fed by a SAML assertion.
// cloudemu does not validate the assertion; it echoes a synthetic subject.
func (h *Handler) assumeRoleWithSAML(w http.ResponseWriter, r *http.Request) {
	if refusedUnderEnforceAuth(w, r, actionAssumeRoleWithSAML,
		"SAML assertions are validated against a registered SAML provider") {
		return
	}

	roleName := roleNameFromArn(r.Form.Get("RoleArn"))
	sessionName := "cloudemu-saml-session"
	assumedArn := "arn:aws:sts::" + h.accountID + ":assumed-role/" + roleName + "/" + sessionName
	assumedRoleID := h.assumedRoleID(r, r.Form.Get("RoleArn"), roleName, sessionName)

	creds, ok := h.mintCredentials(w, durationFromForm(r), awsidentity.Identity{ARN: assumedArn, UserID: assumedRoleID},
		roleOwner(roleName))
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, assumeRoleWithSAMLResponse{
		Xmlns: Namespace,
		Result: assumeRoleWithSAMLResult{
			Credentials: creds,
			AssumedRoleUser: assumedRoleUser{
				AssumedRoleID: assumedRoleID,
				Arn:           assumedArn,
			},
			Subject:       "cloudemu-saml-subject",
			SubjectType:   "persistent",
			Issuer:        r.Form.Get("PrincipalArn"),
			Audience:      "https://signin.aws.amazon.com/saml",
			NameQualifier: "cloudemu",
		},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// getFederationToken returns synthetic temporary credentials for a federated
// user named by the request's Name parameter.
func (h *Handler) getFederationToken(w http.ResponseWriter, r *http.Request) {
	name := r.Form.Get("Name")
	if name == "" {
		name = "cloudemu-federated"
	}

	fedArn := "arn:aws:sts::" + h.accountID + ":federated-user/" + name
	fedUserID := h.accountID + ":" + name

	creds, ok := h.mintCredentials(w, durationFromForm(r), awsidentity.Identity{ARN: fedArn, UserID: fedUserID},
		h.callerOwner(r, KindFederation))
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, getFederationTokenResponse{
		Xmlns: Namespace,
		Result: getFederationTokenResult{
			Credentials: creds,
			FederatedUser: federatedUser{
				FederatedUserID: fedUserID,
				Arn:             fedArn,
			},
		},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// getAccessKeyInfo reports the account an access key belongs to. cloudemu has a
// single configured account, so it always reports that account.
func (h *Handler) getAccessKeyInfo(w http.ResponseWriter, _ *http.Request) {
	awsquery.WriteXMLResponse(w, getAccessKeyInfoResponse{
		Xmlns:    Namespace,
		Result:   getAccessKeyInfoResult{Account: h.accountID},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// decodeAuthorizationMessage returns a synthetic decoded authorization message.
// The real service decodes an encoded authorization failure blob; cloudemu does
// not produce those, so it returns a well-formed placeholder JSON document.
func (h *Handler) decodeAuthorizationMessage(w http.ResponseWriter, _ *http.Request) {
	const decoded = `{"allowed":false,"decodedMessage":"cloudemu does not model authorization decisions"}`

	awsquery.WriteXMLResponse(w, decodeAuthorizationMessageResponse{
		Xmlns:    Namespace,
		Result:   decodeAuthorizationMessageResult{DecodedMessage: decoded},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// durationFromForm reads the optional DurationSeconds parameter, falling back to
// the default session lifetime when it is absent or invalid.
func durationFromForm(r *http.Request) time.Duration {
	if v := r.Form.Get("DurationSeconds"); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}

	return sessionDuration
}

// getSessionToken returns temporary credentials for the caller's own
// identity. A GetSessionToken session represents the same caller, not a role
// or a federated user, so the minted credentials are recorded under the
// identity resolveCallerIdentity resolves for the request that asked for them.
func (h *Handler) getSessionToken(w http.ResponseWriter, r *http.Request) {
	creds, ok := h.mintCredentials(w, durationFromForm(r), h.resolveCallerIdentity(r), h.callerOwner(r, KindSessionToken))
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, getSessionTokenResponse{
		Xmlns:    Namespace,
		Result:   getSessionTokenResult{Credentials: creds},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// synthCredentials builds a set of temporary credentials with an expiration in
// the future. When a session store is wired (EnforceAuth on) it mints unique,
// verifiable credentials and records their secret so the auth gate can verify a
// signature made with them; otherwise it returns the fixed synthetic values it
// always has (default, auth-off behavior is byte-for-byte unchanged). Either
// way, the returned access key id is recorded under identity so a later
// GetCallerIdentity call made with these credentials reflects it.
func (h *Handler) synthCredentials(dur time.Duration, identity awsidentity.Identity, owner SessionOwner) (credentials, error) {
	if dur <= 0 {
		dur = sessionDuration
	}

	if h.sessions != nil {
		owner.ARN, owner.UserID = identity.ARN, identity.UserID

		sess, err := h.sessions.Mint(dur, owner)
		if err != nil {
			return credentials{}, err
		}

		h.identities.Remember(sess.AccessKeyID, identity)

		return credentials{
			AccessKeyID:     sess.AccessKeyID,
			SecretAccessKey: sess.SecretAccessKey,
			SessionToken:    sess.SessionToken,
			Expiration:      sess.Expiration.Format(time.RFC3339),
		}, nil
	}

	const fixedAccessKeyID = "ASIACLOUDEMU000000000"

	h.identities.Remember(fixedAccessKeyID, identity)

	return credentials{
		AccessKeyID:     fixedAccessKeyID,
		SecretAccessKey: "cloudemuSecretAccessKey0000000000000000",
		SessionToken:    "cloudemu-session-token",
		Expiration:      time.Now().UTC().Add(dur).Format(time.RFC3339),
	}, nil
}

// mintCredentials builds temporary credentials representing identity for a
// handler, writing an InternalFailure error response and reporting ok=false
// when credential generation fails closed (a crypto/rand read error).
func (h *Handler) mintCredentials(
	w http.ResponseWriter, dur time.Duration, identity awsidentity.Identity, owner SessionOwner,
) (credentials, bool) {
	creds, err := h.synthCredentials(dur, identity, owner)
	if err != nil {
		awsquery.WriteQueryError(w, Namespace, http.StatusInternalServerError, "InternalFailure",
			"could not generate temporary credentials")

		return credentials{}, false
	}

	return creds, true
}

// roleOwner is the policy owner of a session for the assumed role roleName.
func roleOwner(roleName string) SessionOwner {
	return SessionOwner{PolicyEntity: roleName, Kind: KindRole}
}

// callerOwner is the policy owner of a session of kind the caller mints for
// itself (GetSessionToken, GetFederationToken): the calling IAM user. A caller
// that is itself signing with a session passes that session's policy owner
// on, so a session can never widen its own permissions.
func (h *Handler) callerOwner(r *http.Request, kind SessionKind) SessionOwner {
	p, _ := authctx.PrincipalFrom(r.Context())

	if h.sessions != nil {
		if sess, ok := h.sessions.Lookup(p.AccessKeyID); ok {
			owner := sess.Owner
			owner.Kind = kind

			return owner
		}
	}

	return SessionOwner{PolicyEntity: p.UserName, Kind: kind}
}

// roleNameFromArn extracts the role name (last path segment) from a role ARN
// such as "arn:aws:iam::123456789012:role/path/MyRole". Falls back to a stable
// placeholder when the ARN is missing or malformed.
func roleNameFromArn(arn string) string {
	if arn == "" {
		return "cloudemu-role"
	}

	// Role ARNs are "...:role/<name>" (name may itself contain a path with
	// slashes); take the segment after ":role/", then its last path element.
	name := arn
	if _, after, ok := strings.Cut(arn, ":role/"); ok {
		name = after
	}

	// Trim any trailing slash(es) so a stray "MyRole/" doesn't yield an empty
	// last segment.
	name = strings.TrimRight(name, "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		return "cloudemu-role"
	}

	return name
}
