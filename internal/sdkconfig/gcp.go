package sdkconfig

import (
	"context"
	"net/http"

	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// GCP returns client options for a google-cloud REST client pointed at
// endpoint (including any API suffix the library needs, such as
// "/storage/v1/" for GCS). With an empty token the client sends no
// credentials; with a token every request carries "Authorization: Bearer
// <token>". hc may be nil.
func GCP(endpoint string, hc *http.Client, token string) []option.ClientOption {
	var opts []option.ClientOption

	if endpoint != "" {
		opts = append(opts, option.WithEndpoint(endpoint))
	}

	if token == "" {
		opts = append(opts, option.WithoutAuthentication())
		if hc != nil {
			opts = append(opts, option.WithHTTPClient(hc))
		}

		return opts
	}

	return append(opts, option.WithHTTPClient(bearerClient(hc, token)))
}

// GCPGRPC returns client options for a google-cloud gRPC client pointed at
// the plaintext gRPC listener addr. With a token every call carries it as a
// bearer token.
func GCPGRPC(addr, token string) []option.ClientOption {
	opts := []option.ClientOption{
		option.WithEndpoint(addr),
		option.WithoutAuthentication(),
		option.WithGRPCDialOption(grpc.WithTransportCredentials(insecure.NewCredentials())),
	}

	if token != "" {
		opts = append(opts, option.WithGRPCDialOption(grpc.WithPerRPCCredentials(bearerRPC(token))))
	}

	return opts
}

// bearerClient copies hc (or a default client) and adds the bearer token to
// every request.
func bearerClient(hc *http.Client, token string) *http.Client {
	c := &http.Client{}
	if hc != nil {
		*c = *hc
	}

	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}

	c.Transport = bearerTransport{base: base, value: "Bearer " + token}

	return c
}

type bearerTransport struct {
	base  http.RoundTripper
	value string
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", b.value)

	return b.base.RoundTrip(r)
}

// bearerRPC is a per-call gRPC credential that works over plaintext, which
// is what the emulator's gRPC listener speaks.
type bearerRPC string

func (b bearerRPC) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(b)}, nil
}

func (bearerRPC) RequireTransportSecurity() bool { return false }
