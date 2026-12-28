package sigv4

import (
	"context"
	"crypto/hmac"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/authctx"
)

// PostPolicy is the signature of an S3 browser upload. It comes in the fields
// of the form and covers the base64 policy document, not the request.
// https://docs.aws.amazon.com/AmazonS3/latest/API/sigv4-authentication-HTTPPOST.html
type PostPolicy struct {
	// Policy is the policy field as sent, in base64.
	Policy     string
	Credential string
	Date       string
	Signature  string
}

type postPolicyKey struct{}

// WithPostPolicy returns a copy of ctx whose request is signed with p. Verify
// and the functions that read the credential of a request then use p.
func WithPostPolicy(ctx context.Context, p *PostPolicy) context.Context {
	return context.WithValue(ctx, postPolicyKey{}, p)
}

// HasPostPolicy reports whether r is signed with the policy of a form.
func HasPostPolicy(r *http.Request) bool { return postPolicyOf(r) != nil }

func postPolicyOf(r *http.Request) *PostPolicy {
	p, _ := r.Context().Value(postPolicyKey{}).(*PostPolicy)

	return p
}

// inputs is the signing material of p. The signature covers no header.
func (p *PostPolicy) inputs() (signInputs, error) {
	in, err := buildInputs(p.Credential, "policy", p.Signature, p.Date, false)
	if err != nil {
		return in, err
	}

	in.signedHeaders = nil

	return in, nil
}

// verifyPostPolicy checks the signature of p. What the policy allows, its
// expiration included, is for S3 to check.
func verifyPostPolicy(p *PostPolicy, lookup LookupFunc) (authctx.Principal, error) {
	in, err := p.inputs()
	if err != nil {
		return authctx.Principal{}, err
	}

	secret, principal, ok := lookup(in.accessKeyID)
	if !ok {
		return authctx.Principal{}, ErrUnknownKey()
	}

	want := hex.EncodeToString(sign(signingKey(secret, &in), []byte(p.Policy)))
	if in.service != s3Service || !hmac.Equal([]byte(want), []byte(strings.ToLower(in.signature))) {
		return authctx.Principal{}, errBadSignature()
	}

	return principal, nil
}
