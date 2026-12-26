package scim

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	resMe = "Me"

	// orgIDHeader carries the workspace id: the SDK's CurrentWorkspaceID and the
	// Terraform provider read it from the answer of /Me.
	orgIDHeader = "X-Databricks-Org-Id"

	userSchema = "urn:ietf:params:scim:schemas:core:2.0:User"
)

// serveMe answers GET /Me with the caller as a SCIM User.
func (h *Handler) serveMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)

		return
	}

	ctx := r.Context()
	if p, ok := authctx.AzurePrincipalFrom(ctx); ok {
		ctx = driver.WithCaller(ctx, driver.Caller{ObjectID: p.ObjectID, AppID: p.AppID})
	}

	u, err := h.callers.CurrentUser(ctx, scope.DataPlaneID(ctx))

	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, codeNotFound, cerrors.Message(err))

		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, codeInternal, cerrors.Message(err))

		return
	}

	body, err := selectAttributes(currentUserJSON(u), r.URL.Query().Get("attributes"), r.URL.Query().Get("excludedAttributes"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, err.Error())

		return
	}

	w.Header().Set(orgIDHeader, strconv.FormatInt(u.WorkspaceID, 10))
	writeJSON(w, body)
}

func currentUserJSON(u *driver.CurrentUserInfo) *userJSON {
	out := &userJSON{
		Schemas: []string{userSchema}, ID: u.ID, UserName: u.UserName, DisplayName: u.DisplayName, Active: u.Active,
	}

	if u.Email != "" {
		given, family, _ := strings.Cut(u.DisplayName, " ")
		out.Name = &name{GivenName: given, FamilyName: family}
		out.Emails = []complexValue{{Value: u.Email, Type: "work", Primary: true}}
	}

	for _, g := range u.Groups {
		out.Groups = append(out.Groups, complexValue{Display: g.DisplayName, Type: "direct", Value: g.ID, Ref: resGroups + "/" + g.ID})
	}

	for _, e := range u.Entitlements {
		out.Entitlements = append(out.Entitlements, complexValue{Value: e})
	}

	return out
}

// selectAttributes keeps the top-level attributes a comma-separated list names
// (all without a list) and drops the excluded ones. SCIM compares attribute
// names without case and always returns schemas and id (RFC 7644, 3.9).
func selectAttributes(u *userJSON, attributes, excluded string) (map[string]json.RawMessage, error) {
	b, err := json.Marshal(u)
	if err != nil {
		return nil, err
	}

	var out map[string]json.RawMessage
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}

	keep, drop := attributeSet(attributes), attributeSet(excluded)

	for k := range out {
		attr := strings.ToLower(k)
		if attr == "schemas" || attr == "id" {
			continue
		}

		if drop[attr] || len(keep) > 0 && !keep[attr] {
			delete(out, k)
		}
	}

	return out, nil
}

func attributeSet(list string) map[string]bool {
	set := map[string]bool{}

	for a := range strings.SplitSeq(list, ",") {
		if a = strings.ToLower(strings.TrimSpace(a)); a != "" {
			set[a] = true
		}
	}

	return set
}
