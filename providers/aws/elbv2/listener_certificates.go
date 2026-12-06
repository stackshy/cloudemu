package elbv2

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// maxListenerCertificates is the per-listener quota for additional
// certificates, not counting the default certificate.
const maxListenerCertificates = 25

// AddListenerCertificates adds certificates to the listener's additional list.
// A certificate already in the list is accepted and not added twice. It returns
// the requested certificates, as real ELBv2 does.
func (m *Mock) AddListenerCertificates(
	_ context.Context, listenerARN string, certificateARNs []string,
) ([]driver.Certificate, error) {
	if _, ok := m.listeners.Get(listenerARN); !ok {
		return nil, errors.Newf(errors.NotFound, "listener %q not found", listenerARN)
	}

	m.listenerCertsMu.Lock()
	defer m.listenerCertsMu.Unlock()

	next := slices.Clone(m.listenerCerts[listenerARN])

	for _, arn := range certificateARNs {
		if !slices.Contains(next, arn) {
			next = append(next, arn)
		}
	}

	if len(next) > maxListenerCertificates {
		return nil, errors.Newf(errors.ResourceExhausted,
			"you cannot have more than %d certificates on a listener", maxListenerCertificates)
	}

	m.listenerCerts[listenerARN] = next

	out := make([]driver.Certificate, 0, len(certificateARNs))
	for _, arn := range certificateARNs {
		out = append(out, driver.Certificate{CertificateArn: arn})
	}

	return out, nil
}

// RemoveListenerCertificates removes certificates from the listener's additional
// list. Removing the default certificate is not permitted; a certificate that is
// not in the list is ignored.
func (m *Mock) RemoveListenerCertificates(_ context.Context, listenerARN string, certificateARNs []string) error {
	li, ok := m.listeners.Get(listenerARN)
	if !ok {
		return errors.Newf(errors.NotFound, "listener %q not found", listenerARN)
	}

	for _, c := range li.Certificates {
		if c.IsDefault && slices.Contains(certificateARNs, c.CertificateArn) {
			return errors.New(errors.FailedPrecondition, "you cannot remove the default certificate from a listener")
		}
	}

	m.listenerCertsMu.Lock()
	defer m.listenerCertsMu.Unlock()

	kept := make([]string, 0, len(m.listenerCerts[listenerARN]))

	for _, arn := range m.listenerCerts[listenerARN] {
		if !slices.Contains(certificateARNs, arn) {
			kept = append(kept, arn)
		}
	}

	if len(kept) == 0 {
		delete(m.listenerCerts, listenerARN)
	} else {
		m.listenerCerts[listenerARN] = kept
	}

	return nil
}

// ListListenerCertificates returns the default certificate (IsDefault set)
// followed by the listener's additional certificates in the order they were
// added.
func (m *Mock) ListListenerCertificates(_ context.Context, listenerARN string) ([]driver.Certificate, error) {
	li, ok := m.listeners.Get(listenerARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "listener %q not found", listenerARN)
	}

	m.listenerCertsMu.RLock()
	defer m.listenerCertsMu.RUnlock()

	extra := m.listenerCerts[listenerARN]
	out := make([]driver.Certificate, 0, len(li.Certificates)+len(extra))

	for _, c := range li.Certificates {
		if c.IsDefault {
			out = append(out, c)
		}
	}

	for _, arn := range extra {
		out = append(out, driver.Certificate{CertificateArn: arn})
	}

	return out, nil
}

// dropListenerCerts forgets a deleted listener's additional certificates so a
// recreated ARN does not inherit them.
func (m *Mock) dropListenerCerts(listenerARN string) {
	m.listenerCertsMu.Lock()
	delete(m.listenerCerts, listenerARN)
	m.listenerCertsMu.Unlock()
}
