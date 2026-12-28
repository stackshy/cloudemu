package ocm

import (
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/ocmrest"
	ocmdriver "github.com/stackshy/cloudemu/v2/services/ocm/driver"
)

const (
	identityProvidersPath = "identity_providers"
	htpasswdUsersPath     = "htpasswd_users" //nolint:gosec // G101 false positive: a URL path segment

	// The names of the blocks of the stored provider types.
	blockGitHub = "github"
	blockGitLab = "gitlab"
	blockGoogle = "google"
	blockLDAP   = "ldap"
	blockOpenID = "open_id"

	kindIDP          = "IdentityProvider"
	kindHTPasswdUser = "HTPasswdUser"
)

// serveIdentityProviders routes clusters/{id}/identity_providers and what is
// below it. rest is the path after identity_providers.
func (h *Handler) serveIdentityProviders(w http.ResponseWriter, r *http.Request, cluster string, rest []string) {
	switch {
	case len(rest) == 0:
		serveMethod(w, r, map[string]func(){
			http.MethodGet:  func() { h.listIDPs(w, r, cluster) },
			http.MethodPost: func() { h.createIDP(w, r, cluster) },
		})
	case len(rest) == 1:
		serveMethod(w, r, map[string]func(){
			http.MethodGet:    func() { h.getIDP(w, r, cluster, rest[0]) },
			http.MethodDelete: func() { deleted(w, h.be.DeleteIdentityProvider(r.Context(), cluster, rest[0])) },
		})
	case rest[1] == htpasswdUsersPath:
		h.serveHTPasswdUsers(w, r, cluster, rest[0], rest[2:])
	default:
		writeCErr(w, cerrors.New(cerrors.NotFound, "OCM sub-resource not found: "+r.URL.Path))
	}
}

func (h *Handler) serveHTPasswdUsers(w http.ResponseWriter, r *http.Request, cluster, idp string, rest []string) {
	switch len(rest) {
	case 0:
		serveMethod(w, r, map[string]func(){
			http.MethodGet:  func() { h.listHTPasswdUsers(w, r, cluster, idp) },
			http.MethodPost: func() { h.createHTPasswdUser(w, r, cluster, idp) },
		})
	case 1:
		serveMethod(w, r, map[string]func(){
			http.MethodGet:    func() { h.getHTPasswdUser(w, r, cluster, idp, rest[0]) },
			http.MethodPatch:  func() { h.updateHTPasswdUser(w, r, cluster, idp, rest[0]) },
			http.MethodDelete: func() { deleted(w, h.be.DeleteHTPasswdUser(r.Context(), cluster, idp, rest[0])) },
		})
	default:
		writeCErr(w, cerrors.New(cerrors.NotFound, "OCM sub-resource not found: "+r.URL.Path))
	}
}

// serveMethod runs the entry of the request's method, or answers a 405.
func serveMethod(w http.ResponseWriter, r *http.Request, methods map[string]func()) {
	serve, ok := methods[r.Method]
	if !ok {
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, ocmrest.ReasonMethodNotAllowed, "method not allowed"))

		return
	}

	serve()
}

// deleted answers a delete.
func deleted(w http.ResponseWriter, err error) {
	if err != nil {
		writeCErr(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type htpasswdUserBody struct {
	Username       string `json:"username"`
	Password       string `json:"password"`
	HashedPassword string `json:"hashed_password"`
}

func (b *htpasswdUserBody) input() ocmdriver.HTPasswdUserInput {
	return ocmdriver.HTPasswdUserInput{Username: b.Username, Password: b.Password, HashedPassword: b.HashedPassword}
}

// htpasswdBody is the htpasswd block of a create call: one user, or a list.
type htpasswdBody struct {
	htpasswdUserBody

	Users struct {
		Items []htpasswdUserBody `json:"items"`
	} `json:"users"`
}

func (h *Handler) createIDP(w http.ResponseWriter, r *http.Request, cluster string) {
	var body struct {
		Name          string       `json:"name"`
		Type          string       `json:"type"`
		MappingMethod string       `json:"mapping_method"`
		HTPasswd      htpasswdBody `json:"htpasswd"`
		ocmSettings
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	in := ocmdriver.IdentityProviderInput{
		Name: body.Name, Type: body.Type, MappingMethod: body.MappingMethod, Settings: body.settings(),
	}

	if body.HTPasswd.Username != "" {
		in.Users = append(in.Users, body.HTPasswd.input())
	}

	for i := range body.HTPasswd.Users.Items {
		in.Users = append(in.Users, body.HTPasswd.Users.Items[i].input())
	}

	idp, err := h.be.CreateIdentityProvider(r.Context(), cluster, &in)
	answerIDP(w, http.StatusCreated, idp, err)
}

// ocmSettings are the blocks of the identity provider types the emulator only
// stores. A client secret is not returned, as on OCM.
type ocmSettings struct {
	GitHub json.RawMessage `json:"github,omitempty"`
	GitLab json.RawMessage `json:"gitlab,omitempty"`
	Google json.RawMessage `json:"google,omitempty"`
	LDAP   json.RawMessage `json:"ldap,omitempty"`
	OpenID json.RawMessage `json:"open_id,omitempty"`
}

func (s *ocmSettings) settings() map[string]json.RawMessage {
	out := map[string]json.RawMessage{}

	for name, block := range map[string]json.RawMessage{
		blockGitHub: s.GitHub, blockGitLab: s.GitLab, blockGoogle: s.Google, blockLDAP: s.LDAP, blockOpenID: s.OpenID,
	} {
		if len(block) > 0 {
			out[name] = withoutSecrets(block)
		}
	}

	return out
}

// withoutSecrets drops the credentials of a provider block.
func withoutSecrets(block json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(block, &fields) != nil {
		return block
	}

	delete(fields, "client_secret")
	delete(fields, "bind_password")

	out, err := json.Marshal(fields)
	if err != nil {
		return block
	}

	return out
}

func idpHref(cluster, id string) string {
	return clustersHref + cluster + "/" + identityProvidersPath + "/" + id
}

type ocmIDP struct {
	Kind          string       `json:"kind"`
	ID            string       `json:"id"`
	Href          string       `json:"href"`
	Name          string       `json:"name"`
	Type          string       `json:"type"`
	MappingMethod string       `json:"mapping_method"`
	HTPasswd      *ocmHTPasswd `json:"htpasswd,omitempty"`

	ocmSettings
}

// ocmHTPasswd links to the users of an htpasswd provider.
type ocmHTPasswd struct {
	Users ocmLink `json:"users"`
}

func toOCMIDP(idp *ocmdriver.IdentityProvider) ocmIDP {
	href := idpHref(idp.ClusterID, idp.ID)
	out := ocmIDP{
		Kind: kindIDP, ID: idp.ID, Href: href, Name: idp.Name, Type: idp.Type, MappingMethod: idp.MappingMethod,
		ocmSettings: ocmSettings{
			GitHub: idp.Settings[blockGitHub], GitLab: idp.Settings[blockGitLab], Google: idp.Settings[blockGoogle],
			LDAP: idp.Settings[blockLDAP], OpenID: idp.Settings[blockOpenID],
		},
	}

	if idp.Type == ocmdriver.TypeHTPasswd {
		out.HTPasswd = &ocmHTPasswd{Users: ocmLink{Kind: "HTPasswdUserListLink", Href: href + "/" + htpasswdUsersPath}}
	}

	return out
}

func answerIDP(w http.ResponseWriter, status int, idp *ocmdriver.IdentityProvider, err error) {
	if err != nil {
		writeCErr(w, err)

		return
	}

	writeJSON(w, status, toOCMIDP(idp))
}

func (h *Handler) getIDP(w http.ResponseWriter, r *http.Request, cluster, id string) {
	idp, err := h.be.GetIdentityProvider(r.Context(), cluster, id)
	answerIDP(w, http.StatusOK, idp, err)
}

func (h *Handler) listIDPs(w http.ResponseWriter, r *http.Request, cluster string) {
	idps, err := h.be.ListIdentityProviders(r.Context(), cluster)
	if err != nil {
		writeCErr(w, err)

		return
	}

	items := make([]any, len(idps))
	for i := range idps {
		items[i] = toOCMIDP(&idps[i])
	}

	writeList(w, r, "IdentityProviderList", items)
}

// ocmList is a page of a collection.
type ocmList struct {
	Kind  string `json:"kind"`
	Page  int    `json:"page"`
	Size  int    `json:"size"`
	Total int    `json:"total"`
	Items []any  `json:"items"`
}

// writeList writes the page of items the request asks for.
func writeList(w http.ResponseWriter, r *http.Request, kind string, items []any) {
	page := queryPositiveInt(r.URL.Query().Get("page"), 1)
	size := queryPositiveInt(r.URL.Query().Get("size"), defaultListSize)
	start, end := pageBounds(page, size, len(items))

	writeJSON(w, http.StatusOK, ocmList{Kind: kind, Page: page, Size: end - start, Total: len(items), Items: items[start:end]})
}

type ocmHTPasswdUser struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Href     string `json:"href"`
	Username string `json:"username"`
}

func toOCMUser(cluster, idp string, u *ocmdriver.HTPasswdUser) ocmHTPasswdUser {
	return ocmHTPasswdUser{
		Kind: kindHTPasswdUser, ID: u.ID, Href: idpHref(cluster, idp) + "/" + htpasswdUsersPath + "/" + u.ID, Username: u.Username,
	}
}

func answerUser(w http.ResponseWriter, status int, cluster, idp string, u *ocmdriver.HTPasswdUser, err error) {
	if err != nil {
		writeCErr(w, err)

		return
	}

	writeJSON(w, status, toOCMUser(cluster, idp, u))
}

func (h *Handler) listHTPasswdUsers(w http.ResponseWriter, r *http.Request, cluster, idp string) {
	users, err := h.be.ListHTPasswdUsers(r.Context(), cluster, idp)
	if err != nil {
		writeCErr(w, err)

		return
	}

	items := make([]any, len(users))
	for i := range users {
		items[i] = toOCMUser(cluster, idp, &users[i])
	}

	writeList(w, r, "HTPasswdUserList", items)
}

func (h *Handler) getHTPasswdUser(w http.ResponseWriter, r *http.Request, cluster, idp, id string) {
	u, err := h.be.GetHTPasswdUser(r.Context(), cluster, idp, id)
	answerUser(w, http.StatusOK, cluster, idp, u, err)
}

func (h *Handler) createHTPasswdUser(w http.ResponseWriter, r *http.Request, cluster, idp string) {
	var body htpasswdUserBody
	if !decodeJSON(w, r, &body) {
		return
	}

	u, err := h.be.CreateHTPasswdUser(r.Context(), cluster, idp, body.input())
	answerUser(w, http.StatusCreated, cluster, idp, u, err)
}

// updateHTPasswdUser changes the password of a user.
func (h *Handler) updateHTPasswdUser(w http.ResponseWriter, r *http.Request, cluster, idp, id string) {
	var body htpasswdUserBody
	if !decodeJSON(w, r, &body) {
		return
	}

	u, err := h.be.UpdateHTPasswdUser(r.Context(), cluster, idp, id, body.input())
	answerUser(w, http.StatusOK, cluster, idp, u, err)
}
