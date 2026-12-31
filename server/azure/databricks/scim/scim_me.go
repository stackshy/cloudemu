package scim

import (
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	resMe = "Me"

	// orgIDHeader carries the workspace id: the SDK's CurrentWorkspaceID and the
	// Terraform provider read it from the answer of /Me.
	orgIDHeader = "X-Databricks-Org-Id"
)

// serveMe answers GET /Me with the caller as a SCIM User.
func (h *Handler) serveMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)

		return
	}

	ctx := databricks.CallerContext(r.Context())

	u, err := h.dp.CurrentUser(ctx, scope.DataPlaneID(ctx))
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	body, err := selected(r, currentUserJSON(u))
	if err != nil {
		writeErr(w, cerrors.New(cerrors.Internal, err.Error()))

		return
	}

	w.Header().Set(orgIDHeader, strconv.FormatInt(u.WorkspaceID, 10))
	writeJSON(w, body)
}

func currentUserJSON(u *driver.CurrentUserInfo) *principalJSON {
	out := &principalJSON{
		Schemas: []string{userSchema}, ID: u.ID, UserName: u.UserName, DisplayName: u.DisplayName, Active: &u.Active,
	}

	if u.Email != "" {
		given, family, _ := strings.Cut(u.DisplayName, " ")
		out.Name = &name{GivenName: given, FamilyName: family}
		out.Emails = []complexValue{{Value: u.Email, Type: "work", Primary: true}}
	}

	for _, g := range u.Groups {
		out.Groups = append(out.Groups, complexValue{
			Display: g.DisplayName, Type: "direct", Value: g.ID, Ref: refOf(driver.PrincipalGroup, g.ID),
		})
	}

	for _, e := range u.Entitlements {
		out.Entitlements = append(out.Entitlements, complexValue{Value: e})
	}

	return out
}
