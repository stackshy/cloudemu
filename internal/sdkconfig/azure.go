package sdkconfig

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

const (
	// fakeToken is not a JWT on purpose: with auth off the emulator accepts any
	// bearer token, and tests that exercise --enforce-auth build their own.
	fakeToken    = "fake"
	fakeTokenTTL = time.Hour

	armAudience       = "https://management.azure.com"
	aadAuthorityHost  = "https://login.microsoftonline.com/"
	listenerDialLimit = 10 * time.Second
)

// ErrNoCertificate means a CA bundle passed to a builder holds no PEM
// certificate, so no TLS connection could be trusted.
var ErrNoCertificate = errors.New("sdkconfig: CA bundle holds no PEM certificate")

// ErrUnexpectedHost means a workspace or cluster client was asked to reach a
// host it was not built for.
var ErrUnexpectedHost = errors.New("sdkconfig: request to an unexpected host")

type staticCredential struct{ token string }

func (c staticCredential) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: c.token, ExpiresOn: time.Now().Add(fakeTokenTTL)}, nil
}

// AzureCredential returns a static token credential for Azure SDK clients
// pointed at the emulator. It never contacts Azure AD.
func AzureCredential() azcore.TokenCredential { return staticCredential{token: fakeToken} }

// AzureTokenCredential returns a credential that always presents token, for
// tests under --enforce-auth that send a token the emulator issued or one
// they built.
func AzureTokenCredential(token string) azcore.TokenCredential { return staticCredential{token: token} }

// AzureClientOptions points an ARM client at endpoint with the ARM audience,
// over hc (the client that trusts the emulator's certificate), with retries
// off so a test sees the first response.
func AzureClientOptions(endpoint string, hc *http.Client) *arm.ClientOptions {
	opts := &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.Configuration{
				ActiveDirectoryAuthorityHost: aadAuthorityHost,
				Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
					cloud.ResourceManager: {Endpoint: endpoint, Audience: armAudience},
				},
			},
			Retry: policy.RetryOptions{MaxRetries: -1},
		},
	}

	if hc != nil {
		opts.Transport = hc
	}

	return opts
}

// listenerTransport dials the Azure listener for requests to one of hosts,
// while the request keeps its own host, so the Host header and the TLS server
// name stay the workspace or cluster host a real client would send. A request
// to any other host fails instead of leaving the machine. caPEM is the
// certificate the listener presents; nil means the system roots.
func listenerTransport(azureListener string, hosts []string, caPEM []byte) *http.Transport {
	addr := listenerAddr(azureListener)
	dialer := &net.Dialer{Timeout: listenerDialLimit}

	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(target)
			if err != nil {
				return nil, fmt.Errorf("sdkconfig: dial %q: %w", target, err)
			}

			if !slices.Contains(hosts, strings.ToLower(host)) {
				return nil, fmt.Errorf("%w: %s (serves %s)", ErrUnexpectedHost, host, strings.Join(hosts, ", "))
			}

			return dialer.DialContext(ctx, network, addr)
		},
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2: true,
	}

	if len(caPEM) == 0 {
		return tr
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		tr.DialContext = func(context.Context, string, string) (net.Conn, error) { return nil, ErrNoCertificate }

		return tr
	}

	tr.TLSClientConfig.RootCAs = pool

	return tr
}

// listenerAddr accepts host:port or a URL and returns host:port.
func listenerAddr(s string) string {
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		return u.Host
	}

	return s
}
