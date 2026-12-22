package keyvault

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const (
	issuersSeg  = "issuers"
	contactsSeg = "contacts"
)

type issuerAdminJSON struct {
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Email     string `json:"email_address,omitempty"`
	Phone     string `json:"phone,omitempty"`
}

type issuerCredentialsJSON struct {
	AccountID string `json:"account_id,omitempty"`
	Password  string `json:"pwd,omitempty"`
}

type issuerOrgJSON struct {
	ID     string            `json:"id,omitempty"`
	Admins []issuerAdminJSON `json:"admin_details,omitempty"`
}

type issuerAttributesJSON struct {
	Enabled *bool `json:"enabled,omitempty"`
	Created int64 `json:"created,omitempty"`
	Updated int64 `json:"updated,omitempty"`
}

// issuerJSON is the IssuerBundle request and response body. The password is
// accepted on input and never echoed.
type issuerJSON struct {
	ID          string                 `json:"id,omitempty"`
	Provider    string                 `json:"provider,omitempty"`
	Credentials *issuerCredentialsJSON `json:"credentials,omitempty"`
	OrgDetails  *issuerOrgJSON         `json:"org_details,omitempty"`
	Attributes  *issuerAttributesJSON  `json:"attributes,omitempty"`
}

type issuerItemJSON struct {
	ID       string `json:"id"`
	Provider string `json:"provider,omitempty"`
}

type issuerListJSON struct {
	Value    []issuerItemJSON `json:"value"`
	NextLink *string          `json:"nextLink"`
}

type contactJSON struct {
	Email string `json:"email,omitempty"`
	Name  string `json:"name,omitempty"`
	Phone string `json:"phone,omitempty"`
}

// contactsJSON is the Contacts request and response body.
type contactsJSON struct {
	ID       string        `json:"id,omitempty"`
	Contacts []contactJSON `json:"contacts"`
}

func issuerID(r *http.Request, name string) string {
	return vaultBaseURL(r) + certsPrefix + "/" + issuersSeg + "/" + name
}

func toIssuerJSON(r *http.Request, in *secretsdriver.KVCertificateIssuer) issuerJSON {
	enabled := in.Enabled
	out := issuerJSON{
		ID:         issuerID(r, in.Name),
		Provider:   in.Provider,
		Attributes: &issuerAttributesJSON{Enabled: &enabled, Created: in.Created, Updated: in.Updated},
	}

	if in.AccountID != "" {
		out.Credentials = &issuerCredentialsJSON{AccountID: in.AccountID}
	}

	if in.OrgID != "" || len(in.AdminContacts) > 0 {
		org := &issuerOrgJSON{ID: in.OrgID}
		for _, a := range in.AdminContacts {
			org.Admins = append(org.Admins, issuerAdminJSON{FirstName: a.FirstName, LastName: a.LastName, Email: a.Email, Phone: a.Phone})
		}

		out.OrgDetails = org
	}

	return out
}

// issuerFromJSON overlays the request body onto base (a zero issuer for a set,
// the stored issuer for a patch).
func issuerFromJSON(name string, base *secretsdriver.KVCertificateIssuer, body *issuerJSON) *secretsdriver.KVCertificateIssuer {
	in := *base
	in.Name = name

	if body.Provider != "" {
		in.Provider = body.Provider
	}

	if c := body.Credentials; c != nil {
		in.AccountID, in.Password = c.AccountID, c.Password
	}

	if o := body.OrgDetails; o != nil {
		in.OrgID = o.ID
		in.AdminContacts = nil

		for _, a := range o.Admins {
			in.AdminContacts = append(in.AdminContacts, secretsdriver.KVAdminContact{
				FirstName: a.FirstName, LastName: a.LastName, Email: a.Email, Phone: a.Phone,
			})
		}
	}

	if a := body.Attributes; a != nil && a.Enabled != nil {
		in.Enabled = *a.Enabled
	}

	return &in
}

func writeConfigErr(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsNotFound(err):
		writeErr(w, http.StatusNotFound, "CertificateIssuerNotFound", cerrors.Message(err))
	default:
		writeCertErr(w, err)
	}
}

// routeIssuers dispatches /certificates/issuers[/{name}].
func (h *CertsHandler) routeIssuers(w http.ResponseWriter, r *http.Request, name string) {
	if h.cfg == nil {
		writeErr(w, http.StatusInternalServerError, "InternalServerError", "Key Vault certificate issuer backend unavailable")
		return
	}

	if name == "" {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "BadRequest", "unsupported Key Vault operation")
			return
		}

		h.listIssuers(w, r)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.setIssuer(w, r, name, false)
	case http.MethodPatch:
		h.setIssuer(w, r, name, true)
	case http.MethodGet:
		h.getIssuer(w, r, name)
	case http.MethodDelete:
		h.deleteIssuer(w, r, name)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "BadRequest", "unsupported Key Vault operation")
	}
}

func (h *CertsHandler) setIssuer(w http.ResponseWriter, r *http.Request, name string, patch bool) {
	var body issuerJSON
	if !wire.DecodeJSON(w, r, &body) {
		return
	}

	base := &secretsdriver.KVCertificateIssuer{Enabled: true}

	if patch {
		cur, err := h.cfg.GetCertificateIssuer(r.Context(), vaultFromRequest(r), name)
		if err != nil {
			writeConfigErr(w, err)
			return
		}

		base = cur
	}

	in, err := h.cfg.SetCertificateIssuer(r.Context(), vaultFromRequest(r), issuerFromJSON(name, base, &body))
	if err != nil {
		writeConfigErr(w, err)
		return
	}

	writeJSON(w, toIssuerJSON(r, in))
}

func (h *CertsHandler) getIssuer(w http.ResponseWriter, r *http.Request, name string) {
	in, err := h.cfg.GetCertificateIssuer(r.Context(), vaultFromRequest(r), name)
	if err != nil {
		writeConfigErr(w, err)
		return
	}

	writeJSON(w, toIssuerJSON(r, in))
}

func (h *CertsHandler) deleteIssuer(w http.ResponseWriter, r *http.Request, name string) {
	in, err := h.cfg.DeleteCertificateIssuer(r.Context(), vaultFromRequest(r), name)
	if err != nil {
		writeConfigErr(w, err)
		return
	}

	writeJSON(w, toIssuerJSON(r, in))
}

func (h *CertsHandler) listIssuers(w http.ResponseWriter, r *http.Request) {
	list, err := h.cfg.ListCertificateIssuers(r.Context(), vaultFromRequest(r))
	if err != nil {
		writeConfigErr(w, err)
		return
	}

	list, next, ok := pageOf(w, r, list)
	if !ok {
		return
	}

	items := make([]issuerItemJSON, 0, len(list))
	for i := range list {
		items = append(items, issuerItemJSON{ID: issuerID(r, list[i].Name), Provider: list[i].Provider})
	}

	writeJSON(w, issuerListJSON{Value: items, NextLink: next})
}

// routeContacts dispatches /certificates/contacts.
func (h *CertsHandler) routeContacts(w http.ResponseWriter, r *http.Request) {
	if h.cfg == nil {
		writeErr(w, http.StatusInternalServerError, "InternalServerError", "Key Vault certificate contacts backend unavailable")
		return
	}

	vault := vaultFromRequest(r)

	var (
		list []secretsdriver.KVCertificateContact
		err  error
	)

	switch r.Method {
	case http.MethodPut:
		var body contactsJSON
		if !wire.DecodeJSON(w, r, &body) {
			return
		}

		in := make([]secretsdriver.KVCertificateContact, 0, len(body.Contacts))
		for _, c := range body.Contacts {
			in = append(in, secretsdriver.KVCertificateContact{Email: c.Email, Name: c.Name, Phone: c.Phone})
		}

		list, err = h.cfg.SetCertificateContacts(r.Context(), vault, in)
	case http.MethodGet:
		list, err = h.cfg.GetCertificateContacts(r.Context(), vault)
	case http.MethodDelete:
		list, err = h.cfg.DeleteCertificateContacts(r.Context(), vault)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "BadRequest", "unsupported Key Vault operation")
		return
	}

	if cerrors.IsNotFound(err) {
		writeErr(w, http.StatusNotFound, "ContactsNotFound", "Contacts not found.")
		return
	}

	if err != nil {
		writeConfigErr(w, err)
		return
	}

	out := contactsJSON{ID: vaultBaseURL(r) + certsPrefix + "/" + contactsSeg, Contacts: make([]contactJSON, 0, len(list))}
	for _, c := range list {
		out.Contacts = append(out.Contacts, contactJSON{Email: c.Email, Name: c.Name, Phone: c.Phone})
	}

	writeJSON(w, out)
}
