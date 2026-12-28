package sts

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server/authctx"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// Forbids reports whether a credential of kind k may never perform action,
// whatever its policies say. From the IAM User Guide, "Compare AWS STS
// credentials":
//
//   - AssumeRole-family credentials cannot call GetFederationToken or
//     GetSessionToken.
//   - GetSessionToken credentials cannot call IAM (cloudemu does not verify
//     MFA, so the MFA exception never applies) and cannot call STS except
//     AssumeRole and GetCallerIdentity.
//   - GetFederationToken credentials cannot call IAM, nor STS except
//     GetCallerIdentity.
//
// sts:TagSession and sts:SetSourceIdentity are permissions of an AssumeRole
// call, not operations, so they follow AssumeRole.
func Forbids(k iamdriver.SessionKind, action string) bool {
	svc, op, _ := strings.Cut(action, ":")

	isOp := func(names ...string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(op, n) })
	}

	iam, sts := strings.EqualFold(svc, "iam"), strings.EqualFold(svc, "sts")

	switch k {
	case iamdriver.SessionRole:
		return sts && isOp(actionGetSessionToken, actionGetFederationToken)
	case iamdriver.SessionUser:
		return iam || sts && !isOp(actionAssumeRole, actionGetCallerIdentity, "TagSession", "SetSourceIdentity")
	case iamdriver.SessionFederation:
		return iam || sts && !isOp(actionGetCallerIdentity)
	case iamdriver.SessionNone:
	}

	return false
}

// mintCredentials issues temporary credentials that act as owner, for the
// DurationSeconds and with the session policies of the request. It writes an InternalFailure and reports false
// when the driver cannot issue them.
func (h *Handler) mintCredentials(w http.ResponseWriter, r *http.Request, owner iamdriver.SessionOwner) (credentials, bool) {
	if owner.Kind != iamdriver.SessionUser { // GetSessionToken takes no policy
		owner.SessionPolicy = r.Form.Get("Policy")
		owner.SessionPolicyARNs = strings.Join(policyARNs(r), " ")
	}

	lifetime, err := durationFromForm(r)
	if err != nil {
		writeErr(w, err)

		return credentials{}, false
	}

	s, err := h.sessions.IssueSession(r.Context(), lifetime, owner)
	if err != nil {
		writeErr(w, err)

		return credentials{}, false
	}

	return credentials{
		AccessKeyID:     s.AccessKeyID,
		SecretAccessKey: s.SecretAccessKey,
		SessionToken:    s.SessionToken,
		Expiration:      s.Expiration.UTC().Format(time.RFC3339),
	}, true
}

// policyARNs reads the managed session policies of a request
// (PolicyArns.member.N.arn).
func policyARNs(r *http.Request) []string {
	var out []string

	for i := 1; i <= maxSessionTags; i++ {
		arn := r.Form.Get("PolicyArns.member." + strconv.Itoa(i) + ".arn")
		if arn == "" {
			break
		}

		out = append(out, arn)
	}

	return out
}

// roleOwner is the owner of a session for the assumed role roleName.
func roleOwner(arn, userID, roleName string) iamdriver.SessionOwner {
	return iamdriver.SessionOwner{ARN: arn, UserID: userID, PolicyEntity: roleName, Kind: iamdriver.SessionRole}
}

// callerOwner is the owner of a session of kind the caller mints for itself
// (GetSessionToken, GetFederationToken), governed by the calling IAM user's
// policies. A caller that is itself signing with a session passes that
// session's policy entity on, so a session can never widen its own
// permissions.
func (h *Handler) callerOwner(r *http.Request, arn, userID string, kind iamdriver.SessionKind) iamdriver.SessionOwner {
	p, _ := authctx.PrincipalFrom(r.Context())
	owner := iamdriver.SessionOwner{ARN: arn, UserID: userID, PolicyEntity: p.UserName, Kind: kind}

	if own, ok := h.sessions.SessionOwner(r.Context(), p.AccessKeyID); ok {
		owner.PolicyEntity = own.PolicyEntity
	}

	return owner
}
