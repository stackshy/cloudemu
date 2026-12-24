package loadbalancer

// SSL certificate rules. The private key is never stored or returned. A
// Google-managed certificate is reported ACTIVE at once, since there is no DNS
// validation to wait for.

import (
	"crypto/x509"
	"encoding/pem"
	"time"

	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

const (
	certSelfManaged = "SELF_MANAGED"
	certManaged     = "MANAGED"
	certActive      = "ACTIVE"
	certLifetime    = 90 * 24 * time.Hour
)

func (m *Mock) prepareSSLCertificate(res *driver.GCPResource) error {
	delete(res.Body, "privateKey")

	if self, ok := res.Body["selfManaged"].(map[string]any); ok {
		delete(self, "privateKey")
		setDefault(res.Body, "certificate", self["certificate"])
	}

	setDefault(res.Body, fieldType, certSelfManaged)

	switch str(res.Body, fieldType) {
	case certManaged:
		return m.prepareManagedCertificate(res)
	case certSelfManaged:
		describeCertificate(res.Body)
		return nil
	}

	return invalidField(fieldType, res.Body[fieldType])
}

func (m *Mock) prepareManagedCertificate(res *driver.GCPResource) error {
	managed, _ := res.Body["managed"].(map[string]any)
	domains, _ := managed["domains"].([]any)

	if len(domains) == 0 {
		return requiredField("managed.domains")
	}

	status := make(map[string]any, len(domains))

	for _, d := range domains {
		if s, ok := d.(string); ok {
			status[s] = certActive
		}
	}

	managed["status"] = certActive
	managed["domainStatus"] = status
	res.Body["subjectAlternativeNames"] = cloneValue(domains)
	setDefault(res.Body, "expireTime", m.opts.Clock.Now().UTC().Add(certLifetime).Format(time.RFC3339))

	return nil
}

// describeCertificate fills expireTime and subjectAlternativeNames from the PEM
// certificate. A certificate that does not parse is kept without them.
func describeCertificate(body map[string]any) {
	block, _ := pem.Decode([]byte(str(body, "certificate")))
	if block == nil {
		return
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return
	}

	body["expireTime"] = cert.NotAfter.UTC().Format(time.RFC3339)

	names := make([]any, 0, len(cert.DNSNames))
	for _, n := range cert.DNSNames {
		names = append(names, n)
	}

	if len(names) == 0 && cert.Subject.CommonName != "" {
		names = append(names, cert.Subject.CommonName)
	}

	body["subjectAlternativeNames"] = names
}
