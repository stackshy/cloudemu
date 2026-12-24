package keyvault

import (
	"context"
	"sort"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

var _ driver.KeyVaultCertificateConfig = (*Mock)(nil)

// contactsKey is the single slot a vault's certificate contacts live in.
const contactsKey = "contacts"

func cloneIssuer(in *driver.KVCertificateIssuer) *driver.KVCertificateIssuer {
	out := *in
	out.AdminContacts = append([]driver.KVAdminContact(nil), in.AdminContacts...)

	return &out
}

// SetCertificateIssuer creates an issuer or replaces an existing one, keeping
// the original creation time.
func (m *Mock) SetCertificateIssuer(
	_ context.Context, vault string, issuer *driver.KVCertificateIssuer,
) (*driver.KVCertificateIssuer, error) {
	if err := validateObjectName(issuer.Name); err != nil {
		return nil, err
	}

	if issuer.Provider == "" {
		return nil, errors.New(errors.InvalidArgument, "issuer provider is required")
	}

	store := m.vault(vault).issuers
	now := m.opts.Clock.Now().UTC().Unix()

	in := cloneIssuer(issuer)
	in.Created, in.Updated = now, now

	if prev, ok := store.Get(issuer.Name); ok {
		in.Created = prev.Created
	}

	store.Set(issuer.Name, in)

	return cloneIssuer(in), nil
}

// GetCertificateIssuer returns an issuer by name.
func (m *Mock) GetCertificateIssuer(_ context.Context, vault, name string) (*driver.KVCertificateIssuer, error) {
	in, ok := m.vault(vault).issuers.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "Issuer with name %q was not found in this key vault.", name)
	}

	return cloneIssuer(in), nil
}

// ListCertificateIssuers returns the vault's issuers ordered by name.
func (m *Mock) ListCertificateIssuers(_ context.Context, vault string) ([]driver.KVCertificateIssuer, error) {
	all := m.vault(vault).issuers.All()
	out := make([]driver.KVCertificateIssuer, 0, len(all))

	for _, in := range all {
		out = append(out, *cloneIssuer(in))
	}

	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })

	return out, nil
}

// DeleteCertificateIssuer removes an issuer and returns it.
func (m *Mock) DeleteCertificateIssuer(_ context.Context, vault, name string) (*driver.KVCertificateIssuer, error) {
	store := m.vault(vault).issuers

	in, ok := store.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "Issuer with name %q was not found in this key vault.", name)
	}

	store.Delete(name)

	return cloneIssuer(in), nil
}

// SetCertificateContacts replaces the vault's certificate contact list.
func (m *Mock) SetCertificateContacts(
	_ context.Context, vault string, contacts []driver.KVCertificateContact,
) ([]driver.KVCertificateContact, error) {
	cp := append([]driver.KVCertificateContact{}, contacts...)
	m.vault(vault).contacts.Set(contactsKey, &cp)

	return append([]driver.KVCertificateContact{}, cp...), nil
}

// GetCertificateContacts returns the vault's contacts, or NotFound when none
// have been set.
func (m *Mock) GetCertificateContacts(_ context.Context, vault string) ([]driver.KVCertificateContact, error) {
	cp, ok := m.vault(vault).contacts.Get(contactsKey)
	if !ok {
		return nil, errors.New(errors.NotFound, "certificate contacts not set")
	}

	return append([]driver.KVCertificateContact{}, *cp...), nil
}

// DeleteCertificateContacts removes the contacts and returns what was set.
func (m *Mock) DeleteCertificateContacts(_ context.Context, vault string) ([]driver.KVCertificateContact, error) {
	store := m.vault(vault).contacts

	cp, ok := store.Get(contactsKey)
	if !ok {
		return nil, errors.New(errors.NotFound, "certificate contacts not set")
	}

	store.Delete(contactsKey)

	return append([]driver.KVCertificateContact{}, *cp...), nil
}
