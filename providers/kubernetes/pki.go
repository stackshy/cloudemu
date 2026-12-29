package kubernetes

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"fmt"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/k8spki"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var (
	_ snapshot.Snapshottable = (*PKI)(nil)
	_ config.ClusterCA       = (*PKI)(nil)
)

// PKI is the certificate authority of the data plane: every cluster advertises
// it and the Kubernetes listener serves certificates it signs. It is saved, so
// a kubeconfig stays valid across a restart or a restore. Pass it to the
// providers with config.WithClusterCA.
type PKI struct {
	clock config.Clock

	mu sync.Mutex
	// ca is nil until the first use: an RSA key costs too much for a provider
	// that never creates a cluster.
	ca *k8spki.Authority
}

// NewPKI returns a PKI that makes its CA on first use.
func NewPKI(opts ...config.Option) *PKI {
	return &PKI{clock: config.NewOptions(opts...).Clock}
}

// EnsureClusterCA gives opts a CA of their own when they have none. The managed
// Kubernetes services call it when they are built, so the services of one
// provider advertise one CA also without config.WithClusterCA.
func EnsureClusterCA(opts *config.Options) {
	if opts != nil && opts.ClusterCA == nil {
		opts.ClusterCA = NewPKI(config.WithClock(opts.Clock))
	}
}

func (p *PKI) authority() (*k8spki.Authority, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.ca == nil {
		ca, err := k8spki.NewAuthority(p.clock.Now(), rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("kubernetes: cluster CA: %w", err)
		}

		p.ca = ca
	}

	return p.ca, nil
}

// CertPEM returns the CA certificate in PEM. It is nil only when the CA cannot
// be generated, which ServingCertificate and Snapshot report.
func (p *PKI) CertPEM() []byte {
	ca, err := p.authority()
	if err != nil {
		return nil
	}

	return ca.CertPEM()
}

// ServingCertificate returns the certificate the data plane presents for hosts
// and for serverName, the name a client asks for.
func (p *PKI) ServingCertificate(hosts []string, serverName string) (*tls.Certificate, error) {
	ca, err := p.authority()
	if err != nil {
		return nil, err
	}

	return ca.ServingCertificate(p.clock.Now(), rand.Reader, hosts, serverName)
}

// ServingTLSConfig returns the TLS configuration of a data plane reachable at
// hosts. It follows a Restore.
func (p *PKI) ServingTLSConfig(hosts []string) *tls.Config {
	return k8spki.TLSConfig(func(serverName string) (*tls.Certificate, error) {
		return p.ServingCertificate(hosts, serverName)
	})
}

// Snapshot serializes the CA. It makes the CA when no client has asked for one
// yet, so the CA of a saved server never changes after the save.
func (p *PKI) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	ca, err := p.authority()
	if err != nil {
		return nil, err
	}

	return snapshot.Encoded(ca)
}

// Restore installs the saved CA. The next TLS handshake and the next read of a
// cluster use it.
func (p *PKI) Restore(_ context.Context, seg snapshot.Segment) error {
	ca, err := k8spki.ParseAuthority(seg.State, rand.Reader)
	if err != nil {
		return fmt.Errorf("kubernetes: cluster CA: %w", err)
	}

	p.mu.Lock()
	p.ca = ca
	p.mu.Unlock()

	return nil
}
