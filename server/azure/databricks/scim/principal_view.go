package scim

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

const (
	userSchema             = "urn:ietf:params:scim:schemas:core:2.0:User"
	groupSchema            = "urn:ietf:params:scim:schemas:core:2.0:Group"
	servicePrincipalSchema = "urn:ietf:params:scim:schemas:core:2.0:ServicePrincipal"
)

// complexValue mirrors the SCIM multi-valued attribute shape (emails, members,
// roles, entitlements, groups).
type complexValue struct {
	Display string `json:"display,omitempty"`
	Primary bool   `json:"primary,omitempty"`
	Ref     string `json:"$ref,omitempty"`
	Type    string `json:"type,omitempty"`
	Value   string `json:"value,omitempty"`
}

// name mirrors the SCIM name sub-object.
type name struct {
	FamilyName string `json:"familyName,omitempty"`
	GivenName  string `json:"givenName,omitempty"`
}

// principalJSON is the wire shape of a user, a group or a service principal.
// Each has only some of the attributes.
type principalJSON struct {
	Schemas       []string       `json:"schemas,omitempty"`
	ID            string         `json:"id,omitempty"`
	UserName      string         `json:"userName,omitempty"`
	ApplicationID string         `json:"applicationId,omitempty"`
	DisplayName   string         `json:"displayName,omitempty"`
	Active        *bool          `json:"active,omitempty"`
	ExternalID    string         `json:"externalId,omitempty"`
	Name          *name          `json:"name,omitempty"`
	Emails        []complexValue `json:"emails,omitempty"`
	Members       []complexValue `json:"members,omitempty"`
	Entitlements  []complexValue `json:"entitlements,omitempty"`
	Roles         []complexValue `json:"roles,omitempty"`
	Groups        []complexValue `json:"groups,omitempty"`
}

// principal returns the driver's form of a request body. active stands in for
// an attribute the body leaves out.
func (in *principalJSON) principal(kind driver.PrincipalKind, id string, active bool) driver.Principal {
	p := driver.Principal{
		Kind: kind, ID: id, DisplayName: in.DisplayName, ExternalID: in.ExternalID, Active: active,
		Entitlements: values(in.Entitlements), Roles: values(in.Roles),
	}

	if in.Active != nil {
		p.Active = *in.Active
	}

	switch kind {
	case driver.PrincipalUser:
		p.UserName, p.Emails = in.UserName, values(in.Emails)

		if in.Name != nil {
			p.GivenName, p.FamilyName = in.Name.GivenName, in.Name.FamilyName
		}
	case driver.PrincipalServicePrincipal:
		p.ApplicationID = in.ApplicationID
	case driver.PrincipalGroup:
		p.Members, p.Active = values(in.Members), false
	}

	return p
}

func viewPrincipal(p *driver.Principal) *principalJSON {
	out := &principalJSON{
		ID: p.ID, UserName: p.UserName, ApplicationID: p.ApplicationID, DisplayName: p.DisplayName, ExternalID: p.ExternalID,
		Emails: complexValues(p.Emails), Members: complexValues(p.Members), Entitlements: complexValues(p.Entitlements),
		Roles: complexValues(p.Roles), Groups: complexValues(p.Groups),
	}

	switch p.Kind {
	case driver.PrincipalUser:
		out.Schemas, out.Active = []string{userSchema}, &p.Active

		if p.GivenName != "" || p.FamilyName != "" {
			out.Name = &name{GivenName: p.GivenName, FamilyName: p.FamilyName}
		}
	case driver.PrincipalServicePrincipal:
		out.Schemas, out.Active = []string{servicePrincipalSchema}, &p.Active
	case driver.PrincipalGroup:
		out.Schemas = []string{groupSchema}
	}

	return out
}

func values(in []complexValue) []driver.PrincipalValue {
	out := make([]driver.PrincipalValue, 0, len(in))
	for _, v := range in {
		out = append(out, driver.PrincipalValue{Value: v.Value, Display: v.Display, Type: v.Type, Primary: v.Primary})
	}

	return out
}

func complexValues(in []driver.PrincipalValue) []complexValue {
	out := make([]complexValue, 0, len(in))
	for _, v := range in {
		out = append(out, complexValue{
			Value: v.Value, Display: v.Display, Type: v.Type, Primary: v.Primary, Ref: refOf(v.Kind, v.Value),
		})
	}

	return out
}

// refOf returns the relative URL of a principal, "" for a value that is none.
func refOf(kind driver.PrincipalKind, id string) string {
	switch kind {
	case driver.PrincipalUser:
		return resUsers + "/" + id
	case driver.PrincipalGroup:
		return resGroups + "/" + id
	case driver.PrincipalServicePrincipal:
		return resServicePrincipals + "/" + id
	default:
		return ""
	}
}

// selected keeps the top-level attributes the attributes parameter of r names
// (all without it) and drops the ones excludedAttributes names. SCIM compares
// attribute names without case and always returns schemas and id (RFC 7644,
// 3.9).
func selected(r *http.Request, p *principalJSON) (map[string]json.RawMessage, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}

	var out map[string]json.RawMessage
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}

	keep, drop := attributeSet(r.URL.Query().Get("attributes")), attributeSet(r.URL.Query().Get("excludedAttributes"))

	for k := range out {
		attr := strings.ToLower(k)
		if attr == "schemas" || attr == attrID {
			continue
		}

		if drop[attr] || len(keep) > 0 && !keep[attr] {
			delete(out, k)
		}
	}

	return out, nil
}

// attributeSet returns the top-level attributes of a comma-separated list:
// emails.value asks for emails.
func attributeSet(list string) map[string]bool {
	set := map[string]bool{}

	for a := range strings.SplitSeq(list, ",") {
		if a, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(a)), "."); a != "" {
			set[a] = true
		}
	}

	return set
}
