package appsync

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

const (
	keyDomainNameConfig  = "domainNameConfig"
	keyDomainNameConfigs = "domainNameConfigs"
	keyAPIAssociation    = "apiAssociation"
	keyNextToken         = "nextToken"
	keyDomainName        = "domainName"
)

// domainBody is a Create/UpdateDomainName request.
type domainBody struct {
	DomainName     string            `json:"domainName"`
	CertificateArn string            `json:"certificateArn"`
	Description    string            `json:"description"`
	Tags           map[string]string `json:"tags"`
}

// serveDomainNames routes /v1/domainnames[/{name}[/apiassociation]].
func (h *Handler) serveDomainNames(w http.ResponseWriter, r *http.Request, rest []string) {
	switch len(rest) {
	case 0:
		switch r.Method {
		case http.MethodPost:
			h.writeDomain(w, r, "", false)
		case http.MethodGet:
			h.listDomains(w, r)
		default:
			methodNotAllowed(w)
		}
	case 1:
		h.serveDomainItem(w, r, rest[0])
	case 2: //nolint:mnd // /{name}/apiassociation
		if rest[1] != segAPIAssociation {
			notFoundPath(w, r.URL.Path)

			return
		}

		h.serveAPIAssociation(w, r, rest[0])
	default:
		notFoundPath(w, r.URL.Path)
	}
}

func (h *Handler) serveDomainItem(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodGet:
		out, err := h.as.GetDomainName(r.Context(), name)
		h.respondDomain(w, out, err)
	case http.MethodPost:
		h.writeDomain(w, r, name, true)
	case http.MethodDelete:
		h.respondEmpty(w, h.as.DeleteDomainName(r.Context(), name))
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) writeDomain(w http.ResponseWriter, r *http.Request, name string, update bool) {
	raw, ok := decodeBodyMap(w, r)
	if !ok {
		return
	}

	var body domainBody
	if !unmarshalBody(w, raw, &body) {
		return
	}

	in := &driver.DomainNameInput{
		DomainName: body.DomainName, CertificateArn: body.CertificateArn, Description: body.Description, Tags: body.Tags,
	}

	var (
		out *driver.DomainName
		err error
	)

	if update {
		in.DomainName = name
		out, err = h.as.UpdateDomainName(r.Context(), in)
	} else {
		out, err = h.as.CreateDomainName(r.Context(), in)
	}

	h.respondDomain(w, out, err)
}

func (h *Handler) listDomains(w http.ResponseWriter, r *http.Request) {
	domains, next, err := h.as.ListDomainNames(r.Context(), pageFromQuery(r))
	if err != nil {
		writeErr(w, err)

		return
	}

	items := make([]map[string]any, 0, len(domains))
	for i := range domains {
		items = append(items, domainToWire(&domains[i]))
	}

	resp := map[string]any{keyDomainNameConfigs: items}
	if next != "" {
		resp[keyNextToken] = next
	}

	writeJSON(w, resp)
}

func (*Handler) respondDomain(w http.ResponseWriter, d *driver.DomainName, err error) {
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{keyDomainNameConfig: domainToWire(d)})
}

func domainToWire(d *driver.DomainName) map[string]any {
	out := map[string]any{
		keyDomainName: d.DomainName, "domainNameArn": d.DomainNameArn, "certificateArn": d.CertificateArn,
		"appsyncDomainName": d.AppsyncDomainName, "hostedZoneId": d.HostedZoneID,
	}

	if d.Description != "" {
		out["description"] = d.Description
	}

	if len(d.Tags) > 0 {
		out["tags"] = d.Tags
	}

	return out
}

// serveAPIAssociation routes /v1/domainnames/{name}/apiassociation.
func (h *Handler) serveAPIAssociation(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodPost:
		raw, ok := decodeBodyMap(w, r)
		if !ok {
			return
		}

		var body struct {
			APIID string `json:"apiId"`
		}

		if !unmarshalBody(w, raw, &body) {
			return
		}

		out, err := h.as.AssociateAPI(r.Context(), name, body.APIID)
		h.respondAssociation(w, out, err)
	case http.MethodGet:
		out, err := h.as.GetAPIAssociation(r.Context(), name)
		h.respondAssociation(w, out, err)
	case http.MethodDelete:
		h.respondEmpty(w, h.as.DisassociateAPI(r.Context(), name))
	default:
		methodNotAllowed(w)
	}
}

func (*Handler) respondAssociation(w http.ResponseWriter, a *driver.APIAssociation, err error) {
	if err != nil {
		writeErr(w, err)

		return
	}

	out := map[string]any{keyDomainName: a.DomainName, "apiId": a.APIID, "associationStatus": a.AssociationStatus}
	if a.DeploymentDetail != "" {
		out["deploymentDetail"] = a.DeploymentDetail
	}

	writeJSON(w, map[string]any{keyAPIAssociation: out})
}
