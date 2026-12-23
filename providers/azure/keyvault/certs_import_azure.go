package keyvault

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // x5t is defined by Key Vault as the SHA-1 thumbprint of the DER cert
	"crypto/x509"
	"encoding/json"
	"math"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const (
	defaultLifetimePercentage = 80
	hoursPerMonth             = 24 * 30
)

// ImportCertificate stores an existing certificate and its private key as the
// current version of name. The policy returned afterwards is the one derived
// from the certificate (issuer Unknown, subject, SANs, validity, key
// properties) with any members of the caller's policy laid over it.
func (m *Mock) ImportCertificate(
	_ context.Context, vault, name string, params *driver.KVImportCertificateParams,
) (*driver.KVCertificate, error) {
	if err := validateObjectName(name); err != nil {
		return nil, err
	}

	contentType, err := resolveContentType(params.ContentType)
	if err != nil {
		return nil, err
	}

	pc, err := parseImportedCert(contentType, params.Value, params.Password)
	if err != nil {
		return nil, err
	}

	leaf := pc.leaf

	policy, err := mergePolicy(derivedPolicy(leaf, pc.key, contentType), params.PolicyRaw)
	if err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC()
	sum := sha1.Sum(leaf.Raw) //nolint:gosec // x5t is the SHA-1 thumbprint by Key Vault's definition

	v := certVersion{
		versionID:   hexVersion(),
		cer:         copyBytes(leaf.Raw),
		thumbprint:  sum[:],
		contentType: contentType,
		policyRaw:   policy,
		tags:        copyTags(params.Tags),
		enabled:     params.Attributes.Enabled,
		expires:     leaf.NotAfter.Unix(),
		notBefore:   leaf.NotBefore.Unix(),
		created:     now,
		updated:     now,
		current:     true,
	}

	if err := m.issueCertVersion(vault, name, &v, pc.key, leaf, pc.chain); err != nil {
		return nil, err
	}

	kv := v.toKV(name)

	return &kv, nil
}

// derivedPolicy is the policy Key Vault reports for an imported certificate.
func derivedPolicy(leaf *x509.Certificate, key crypto.PrivateKey, contentType string) []byte {
	keyProps := map[string]any{"exportable": true, "reuse_key": false}

	switch k := key.(type) {
	case *rsa.PrivateKey:
		keyProps["kty"], keyProps["key_size"] = ktyRSA, k.N.BitLen()
	case *ecdsa.PrivateKey:
		keyProps["kty"], keyProps["crv"], keyProps["key_size"] = ktyEC, curveName(k.Curve), k.Curve.Params().BitSize
	}

	x509Props := map[string]any{
		"subject":         leaf.Subject.String(),
		"validity_months": int(math.Round(leaf.NotAfter.Sub(leaf.NotBefore).Hours() / hoursPerMonth)),
		"key_usage":       keyUsageNames(leaf.KeyUsage),
		"ekus":            extKeyUsageOIDs(leaf),
	}

	if len(leaf.DNSNames) > 0 {
		x509Props["sans"] = map[string]any{"dns_names": leaf.DNSNames}
	}

	policy := map[string]any{
		"key_props":    keyProps,
		"secret_props": map[string]any{"contentType": contentType},
		"x509_props":   x509Props,
		"lifetime_actions": []any{map[string]any{
			"trigger": map[string]any{"lifetime_percentage": defaultLifetimePercentage},
			"action":  map[string]any{"action_type": "EmailContacts"},
		}},
		"issuer": map[string]any{"name": "Unknown"},
	}

	out, _ := json.Marshal(policy)

	return out
}

// keyUsageNames lists a certificate's key usages by their Key Vault names.
func keyUsageNames(ku x509.KeyUsage) []string {
	names := []struct {
		bit  x509.KeyUsage
		name string
	}{
		{x509.KeyUsageDigitalSignature, "digitalSignature"},
		{x509.KeyUsageContentCommitment, "nonRepudiation"},
		{x509.KeyUsageKeyEncipherment, "keyEncipherment"},
		{x509.KeyUsageDataEncipherment, "dataEncipherment"},
		{x509.KeyUsageKeyAgreement, "keyAgreement"},
		{x509.KeyUsageCertSign, "keyCertSign"},
		{x509.KeyUsageCRLSign, "cRLSign"},
		{x509.KeyUsageEncipherOnly, "encipherOnly"},
		{x509.KeyUsageDecipherOnly, "decipherOnly"},
	}

	out := []string{}

	for _, n := range names {
		if ku&n.bit != 0 {
			out = append(out, n.name)
		}
	}

	return out
}

// extKeyUsageOIDs lists a certificate's extended key usages as dotted OIDs.
func extKeyUsageOIDs(leaf *x509.Certificate) []string {
	oids := map[x509.ExtKeyUsage]string{
		x509.ExtKeyUsageServerAuth:      "1.3.6.1.5.5.7.3.1",
		x509.ExtKeyUsageClientAuth:      "1.3.6.1.5.5.7.3.2",
		x509.ExtKeyUsageCodeSigning:     "1.3.6.1.5.5.7.3.3",
		x509.ExtKeyUsageEmailProtection: "1.3.6.1.5.5.7.3.4",
		x509.ExtKeyUsageTimeStamping:    "1.3.6.1.5.5.7.3.8",
		x509.ExtKeyUsageOCSPSigning:     "1.3.6.1.5.5.7.3.9",
	}

	out := []string{}

	for _, u := range leaf.ExtKeyUsage {
		if oid, ok := oids[u]; ok {
			out = append(out, oid)
		}
	}

	for _, u := range leaf.UnknownExtKeyUsage {
		out = append(out, u.String())
	}

	return out
}

// mergePolicy lays the top-level members of patch over base, the way Key
// Vault applies a policy update: members the patch omits keep their value.
func mergePolicy(base, patch []byte) ([]byte, error) {
	if len(patch) == 0 {
		return copyBytes(base), nil
	}

	merged := map[string]json.RawMessage{}

	if len(base) > 0 {
		if err := json.Unmarshal(base, &merged); err != nil {
			merged = map[string]json.RawMessage{}
		}
	}

	var over map[string]json.RawMessage
	if err := json.Unmarshal(patch, &over); err != nil {
		return nil, errors.New(errors.InvalidArgument, "invalid certificate policy")
	}

	for k, v := range over {
		if string(v) == "null" {
			continue
		}

		merged[k] = v
	}

	return json.Marshal(merged)
}

// UpdateCertificate changes the enabled flag, tags and policy of one version
// (empty version = current). Enabling or disabling a certificate version also
// applies to its backing key and secret version.
func (m *Mock) UpdateCertificate(
	_ context.Context, vault, name, version string, patch *driver.KVCertificatePatch,
) (*driver.KVCertificate, error) {
	cd := liveCert(m.vault(vault).certs, name)
	if cd == nil {
		return nil, errors.Newf(errors.NotFound, "certificate %q not found", name)
	}

	cd.mu.Lock()
	defer cd.mu.Unlock()

	v := findCertVersion(cd, version)
	if v == nil {
		return nil, errors.Newf(errors.NotFound, "version %q not found for certificate %q", version, name)
	}

	if len(patch.PolicyRaw) > 0 {
		cur := findCertVersion(cd, "")

		merged, err := mergePolicy(cur.policyRaw, patch.PolicyRaw)
		if err != nil {
			return nil, err
		}

		cur.policyRaw = merged
	}

	if patch.Enabled != nil {
		v.enabled = *patch.Enabled
		m.setManagedEnabled(vault, name, v.versionID, v.enabled)
	}

	if patch.SetTags {
		v.tags = copyTags(patch.Tags)
	}

	v.updated = m.opts.Clock.Now().UTC()

	kv := v.toKV(name)

	return &kv, nil
}

// UpdateCertificatePolicy merges policy into the current version's policy and
// returns the result.
func (m *Mock) UpdateCertificatePolicy(_ context.Context, vault, name string, policy []byte) ([]byte, error) {
	cd := liveCert(m.vault(vault).certs, name)
	if cd == nil {
		return nil, errors.Newf(errors.NotFound, "certificate %q not found", name)
	}

	cd.mu.Lock()
	defer cd.mu.Unlock()

	cur := findCertVersion(cd, "")
	if cur == nil {
		return nil, errors.Newf(errors.NotFound, "certificate %q not found", name)
	}

	merged, err := mergePolicy(cur.policyRaw, policy)
	if err != nil {
		return nil, err
	}

	cur.policyRaw = merged

	return copyBytes(merged), nil
}

// setManagedEnabled mirrors a certificate version's enabled flag onto the
// managed key and secret version with the same id.
func (m *Mock) setManagedEnabled(vault, name, versionID string, enabled bool) {
	vd := m.vault(vault)

	if sd, ok := vd.secrets.Get(name); ok {
		sd.mu.Lock()
		for i := range sd.versions {
			if sv := &sd.versions[i]; sv.managed && sv.versionID == versionID {
				sv.enabled = enabled
			}
		}
		sd.mu.Unlock()
	}

	if kd, ok := vd.keys.Get(name); ok {
		kd.mu.Lock()
		for i := range kd.versions {
			if kv := &kd.versions[i]; kv.managed && kv.versionID == versionID {
				kv.enabled = enabled
			}
		}
		kd.mu.Unlock()
	}
}
