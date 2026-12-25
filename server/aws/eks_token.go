package aws

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	stssrv "github.com/stackshy/cloudemu/v2/server/aws/sts"
	kubeserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	// eksTokenPrefix starts the bearer token `aws eks get-token` prints.
	eksTokenPrefix = "k8s-aws-v1." //nolint:gosec // G101: a token prefix, not a credential.
	// eksClusterHeader is the signed header that binds a token to a cluster.
	eksClusterHeader = "X-K8s-Aws-Id"
	// eksTokenLifetime is how long EKS accepts a token after it was signed,
	// whatever X-Amz-Expires the presigned URL carries.
	eksTokenLifetime = 15 * time.Minute
	// eksTokenSkew is how far in the future a token's signing time may be.
	eksTokenSkew = 5 * time.Minute
	// eksTokenSigningName is the SigV4 service the presigned URL is signed for.
	eksTokenSigningName = "sts"
)

// EKSTokenVerifier is the AWS adapter of the Kubernetes authenticate stage. It
// accepts the token `aws eks get-token` prints: a presigned STS
// GetCallerIdentity URL whose signed x-k8s-aws-id header is the cluster's name,
// signed by an IAM access key or an STS session the AWS gate knows, at most
// 15 minutes old.
func EKSTokenVerifier(iam iamdriver.IAM, sessions *stssrv.SessionStore, accountID string, clock config.Clock) kubeserver.Verifier {
	resolver, _ := iam.(iamdriver.AccessKeyResolver)

	return func(r *http.Request, cluster k8s.ClusterCredentials, token string) bool {
		req, signedAt, ok := eksPresignedRequest(r.Context(), token, cluster.Name)
		if !ok {
			return false
		}

		if sigv4.Service(req) != eksTokenSigningName {
			return false
		}

		now := clock.Now().UTC()
		if now.After(signedAt.Add(eksTokenLifetime)) || now.Before(signedAt.Add(-eksTokenSkew)) {
			return false
		}

		// The lifetime is checked above, so the signature is checked as of the
		// signing time: the URL's own X-Amz-Expires does not apply to EKS.
		at := signedAtClock(signedAt)

		akid := sigv4.AccessKeyID(req)
		if !strings.HasPrefix(akid, tempCredentialPrefix) {
			_, aerr := sigv4.Verify(req, nil, resolverLookup(req, resolver), at)

			return aerr == nil
		}

		if sessions == nil {
			return false
		}

		if sess, ok := sessions.Lookup(akid); !ok || now.After(sess.Expiration) {
			return false
		}

		_, _, aerr := verifyTempCredential(req, nil, akid, accountID, sessions, at)

		return aerr == nil
	}
}

// eksPresignedRequest rebuilds the STS request an EKS token presigns, with the
// cluster name as its x-k8s-aws-id header, and returns its signing time. It
// reports false for anything but a presigned GetCallerIdentity call that signs
// that header and the host.
func eksPresignedRequest(ctx context.Context, token, clusterName string) (*http.Request, time.Time, bool) {
	encoded, found := strings.CutPrefix(token, eksTokenPrefix)
	if !found || clusterName == "" {
		return nil, time.Time{}, false
	}

	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(encoded, "="))
	if err != nil {
		return nil, time.Time{}, false
	}

	u, err := url.Parse(string(raw))
	if err != nil || u.Host == "" {
		return nil, time.Time{}, false
	}

	q := u.Query()
	if !isEKSPresign(q) {
		return nil, time.Time{}, false
	}

	signedAt, err := time.Parse("20060102T150405Z", q.Get("X-Amz-Date"))
	if err != nil {
		return nil, time.Time{}, false
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return nil, time.Time{}, false
	}

	req.Host = u.Host
	req.Header.Set(eksClusterHeader, clusterName)

	return req, signedAt, true
}

// isEKSPresign reports whether q presigns GetCallerIdentity and signs the host
// and x-k8s-aws-id headers.
func isEKSPresign(q url.Values) bool {
	signed := strings.Split(strings.ToLower(q.Get("X-Amz-SignedHeaders")), ";")

	return q.Get("Action") == "GetCallerIdentity" && slices.Contains(signed, "host") &&
		slices.Contains(signed, strings.ToLower(eksClusterHeader))
}

// signedAtClock is a clock stopped at a token's signing time.
type signedAtClock time.Time

func (c signedAtClock) Now() time.Time                       { return time.Time(c) }
func (c signedAtClock) Since(t time.Time) time.Duration      { return time.Time(c).Sub(t) }
func (signedAtClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
