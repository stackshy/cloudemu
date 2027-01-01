package ai

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	csdriver "github.com/stackshy/cloudemu/v2/services/azureai/driver"
)

const (
	connKeyID         = "id"
	connKeyName       = "name"
	connKeyType       = "type"
	connKeyProperties = "properties"
	connKeyValue      = "value"
	connKeyAuthType   = "authType"
	connKeyCategory   = "category"
	connKeyTarget     = "target"
	connKeyMetadata   = "metadata"
)

func csConnectionJSON(resType string, c *csdriver.AccountConnection) map[string]any {
	props := map[string]any{
		connKeyAuthType: c.AuthType,
	}

	setOptionalConnectionStrings(props, c)
	setOptionalConnectionExtras(props, c)

	return map[string]any{
		connKeyID:         c.ID,
		connKeyName:       c.Name,
		connKeyType:       resType,
		connKeyProperties: props,
	}
}

func setOptionalConnectionStrings(props map[string]any, c *csdriver.AccountConnection) {
	if c.Category != "" {
		props[connKeyCategory] = c.Category
	}

	if c.Target != "" {
		props[connKeyTarget] = c.Target
	}

	if c.Error != "" {
		props["error"] = c.Error
	}

	if c.ExpiryTime != "" {
		props["expiryTime"] = c.ExpiryTime
	}

	if c.PeRequirement != "" {
		props["peRequirement"] = c.PeRequirement
	}

	if c.PeStatus != "" {
		props["peStatus"] = c.PeStatus
	}
}

func setOptionalConnectionExtras(props map[string]any, c *csdriver.AccountConnection) {
	if c.IsSharedToAll != nil {
		props["isSharedToAll"] = *c.IsSharedToAll
	}

	if c.Metadata != nil {
		props[connKeyMetadata] = c.Metadata
	}

	if c.SharedUserList != nil {
		props["sharedUserList"] = c.SharedUserList
	}

	if c.UseWorkspaceManagedIdentity != nil {
		props["useWorkspaceManagedIdentity"] = *c.UseWorkspaceManagedIdentity
	}

	if creds := sanitizeConnectionCredentials(c.Credentials); len(creds) > 0 {
		props["credentials"] = creds
	}
}

func isConnectionSecretKey(key string) bool {
	lower := strings.ToLower(key)
	if strings.HasSuffix(lower, "password") || strings.HasSuffix(lower, "secret") {
		return true
	}

	switch lower {
	case "key", "keys", "sas", "pat", "developertoken", "refreshtoken",
		"securitytoken", "secretaccesskey", "sastoken", "certificate", "kerberoskeytab":
		return true
	default:
		return false
	}
}

func sanitizeConnectionCredentials(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]any, len(in))

	for k, v := range in {
		if isConnectionSecretKey(k) {
			continue
		}

		if child, ok := v.(map[string]any); ok {
			if cleaned := sanitizeConnectionCredentials(child); len(cleaned) > 0 {
				out[k] = cleaned
			}

			continue
		}

		out[k] = sanitizeConnectionValue(v)
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

func sanitizeConnectionValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return sanitizeConnectionCredentials(t)
	case []any:
		out := make([]any, len(t))
		for i, el := range t {
			out[i] = sanitizeConnectionValue(el)
		}

		return out
	default:
		return v
	}
}

type connectionBody struct {
	Properties *struct {
		AuthType                    *string            `json:"authType"`
		Category                    *string            `json:"category"`
		Target                      *string            `json:"target"`
		Error                       *string            `json:"error"`
		ExpiryTime                  *string            `json:"expiryTime"`
		IsSharedToAll               *bool              `json:"isSharedToAll"`
		Metadata                    *map[string]string `json:"metadata"`
		PeRequirement               *string            `json:"peRequirement"`
		PeStatus                    *string            `json:"peStatus"`
		SharedUserList              *[]string          `json:"sharedUserList"`
		UseWorkspaceManagedIdentity *bool              `json:"useWorkspaceManagedIdentity"`
		Credentials                 *map[string]any    `json:"credentials"`
	} `json:"properties"`
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

func (b *connectionBody) toConfig(rg, account, project, name string) csdriver.AccountConnectionConfig {
	cfg := csdriver.AccountConnectionConfig{
		ResourceGroup: rg, Account: account, Project: project, Name: name,
	}
	if b.Properties == nil {
		return cfg
	}

	p := b.Properties
	cfg.AuthType = derefStr(p.AuthType)
	cfg.Category = derefStr(p.Category)
	cfg.Target = derefStr(p.Target)
	cfg.Error = derefStr(p.Error)
	cfg.ExpiryTime = derefStr(p.ExpiryTime)
	cfg.IsSharedToAll = p.IsSharedToAll
	cfg.PeRequirement = derefStr(p.PeRequirement)
	cfg.PeStatus = derefStr(p.PeStatus)
	cfg.UseWorkspaceManagedIdentity = p.UseWorkspaceManagedIdentity

	if p.Metadata != nil {
		cfg.Metadata = *p.Metadata
	}

	if p.SharedUserList != nil {
		cfg.SharedUserList = *p.SharedUserList
	}

	if p.Credentials != nil {
		cfg.Credentials = *p.Credentials
	}

	return cfg
}

func (b *connectionBody) toUpdate() csdriver.AccountConnectionUpdate {
	if b.Properties == nil {
		return csdriver.AccountConnectionUpdate{}
	}

	p := b.Properties

	return csdriver.AccountConnectionUpdate{
		AuthType:                    p.AuthType,
		Category:                    p.Category,
		Target:                      p.Target,
		Error:                       p.Error,
		ExpiryTime:                  p.ExpiryTime,
		IsSharedToAll:               p.IsSharedToAll,
		Metadata:                    p.Metadata,
		PeRequirement:               p.PeRequirement,
		PeStatus:                    p.PeStatus,
		SharedUserList:              p.SharedUserList,
		UseWorkspaceManagedIdentity: p.UseWorkspaceManagedIdentity,
		Credentials:                 p.Credentials,
	}
}

func parseConnectionFilter(r *http.Request) csdriver.ConnectionListFilter {
	q := r.URL.Query()
	includeAll, _ := strconv.ParseBool(q.Get("includeAll"))

	return csdriver.ConnectionListFilter{
		Category:   q.Get(connKeyCategory),
		Target:     q.Get(connKeyTarget),
		IncludeAll: includeAll,
	}
}

func writeConnectionList(w http.ResponseWriter, resType string, items []csdriver.AccountConnection, err error) {
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(items))
	for i := range items {
		out = append(out, csConnectionJSON(resType, &items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{connKeyValue: out})
}

func writeConnection(w http.ResponseWriter, resType string, c *csdriver.AccountConnection, err error) {
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	azurearm.WriteJSON(w, http.StatusOK, csConnectionJSON(resType, c))
}

type connectionOps struct {
	put   func(*connectionBody) (*csdriver.AccountConnection, error)
	get   func() (*csdriver.AccountConnection, error)
	patch func(*connectionBody) (*csdriver.AccountConnection, error)
	del   func() error
}

func serveConnectionItem(w http.ResponseWriter, r *http.Request, resType string, ops connectionOps) {
	switch r.Method {
	case http.MethodPut:
		var body connectionBody
		if !azurearm.DecodeJSON(w, r, &body) {
			return
		}

		c, err := ops.put(&body)
		writeConnection(w, resType, c, err)
	case http.MethodGet:
		c, err := ops.get()
		writeConnection(w, resType, c, err)
	case http.MethodPatch:
		var body connectionBody
		if !azurearm.DecodeJSON(w, r, &body) {
			return
		}

		c, err := ops.patch(&body)
		writeConnection(w, resType, c, err)
	case http.MethodDelete:
		if err := ops.del(); err != nil && !errors.IsNotFound(err) {
			azurearm.WriteCErr(w, err)

			return
		}

		w.WriteHeader(http.StatusNoContent)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *CognitiveServicesHandler) serveAccountConnections(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.IsExtension() || rp.SubResourceAction != "" || rp.Rest != "" {
		azurearm.RejectChild(w, r, rp)

		return
	}

	resType := csProvider + "/accounts/" + collCSConnections
	rg, account := rp.ResourceGroup, rp.ResourceName

	if rp.SubResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)

			return
		}

		items, err := h.svc.ListAccountConnections(r.Context(), rg, account, parseConnectionFilter(r))
		writeConnectionList(w, resType, items, err)

		return
	}

	name := rp.SubResourceName
	ctx := r.Context()

	serveConnectionItem(w, r, resType, connectionOps{
		put: func(b *connectionBody) (*csdriver.AccountConnection, error) {
			return h.svc.CreateAccountConnection(ctx, b.toConfig(rg, account, "", name))
		},
		get: func() (*csdriver.AccountConnection, error) {
			return h.svc.GetAccountConnection(ctx, rg, account, name)
		},
		patch: func(b *connectionBody) (*csdriver.AccountConnection, error) {
			return h.svc.UpdateAccountConnection(ctx, rg, account, name, b.toUpdate())
		},
		del: func() error { return h.svc.DeleteAccountConnection(ctx, rg, account, name) },
	})
}

func (h *CognitiveServicesHandler) serveProjectConnections(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.IsExtension() || strings.Contains(rp.Rest, "/") {
		azurearm.RejectChild(w, r, rp)

		return
	}

	resType := csProvider + "/accounts/" + collProjects + "/" + collCSConnections
	rg, account, project := rp.ResourceGroup, rp.ResourceName, rp.SubResourceName

	if rp.Rest == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)

			return
		}

		items, err := h.svc.ListProjectConnections(r.Context(), rg, account, project, parseConnectionFilter(r))
		writeConnectionList(w, resType, items, err)

		return
	}

	name := rp.Rest
	ctx := r.Context()

	serveConnectionItem(w, r, resType, connectionOps{
		put: func(b *connectionBody) (*csdriver.AccountConnection, error) {
			return h.svc.CreateProjectConnection(ctx, b.toConfig(rg, account, project, name))
		},
		get: func() (*csdriver.AccountConnection, error) {
			return h.svc.GetProjectConnection(ctx, rg, account, project, name)
		},
		patch: func(b *connectionBody) (*csdriver.AccountConnection, error) {
			return h.svc.UpdateProjectConnection(ctx, rg, account, project, name, b.toUpdate())
		},
		del: func() error { return h.svc.DeleteProjectConnection(ctx, rg, account, project, name) },
	})
}
