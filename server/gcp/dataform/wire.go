package dataform

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dfdriver "github.com/stackshy/cloudemu/v2/services/dataform/driver"
)

// maxBodyBytes caps a decoded request body.
const maxBodyBytes = 8 << 20

// repoResourceName rebuilds a repository's full resource name; it must match the
// driver's stable name.
func repoResourceName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + repositoriesSeg + "/" + id
}

// repositoryBody is the wire shape of a repository create/patch request. The
// nested messages stay raw JSON for the provider to check. The output only
// fields are accepted, as a read-modify-write sends them back, and dropped.
type repositoryBody struct {
	Name                                   string            `json:"name"`
	DisplayName                            string            `json:"displayName"`
	Labels                                 map[string]string `json:"labels"`
	ServiceAccount                         string            `json:"serviceAccount"`
	KmsKeyName                             string            `json:"kmsKeyName"`
	NpmrcEnvironmentVariablesSecretVersion string            `json:"npmrcEnvironmentVariablesSecretVersion"`
	GitRemoteSettings                      json.RawMessage   `json:"gitRemoteSettings"`
	WorkspaceCompilationOverrides          json.RawMessage   `json:"workspaceCompilationOverrides"`
	ContainingFolder                       string            `json:"containingFolder"`
	EndUserAuthConfig                      json.RawMessage   `json:"endUserAuthConfig"`
	SetAuthenticatedUserAdmin              bool              `json:"setAuthenticatedUserAdmin"`

	CreateTime          json.RawMessage `json:"createTime"`
	DataEncryptionState json.RawMessage `json:"dataEncryptionState"`
	InternalMetadata    json.RawMessage `json:"internalMetadata"`
	TeamFolderName      json.RawMessage `json:"teamFolderName"`
}

// toConfig maps a decoded body to a driver config for the given identity.
func (b *repositoryBody) toConfig(project, location, id string) *dfdriver.RepositoryConfig {
	return &dfdriver.RepositoryConfig{
		Project: project, Location: location, ID: id,
		DisplayName:                            b.DisplayName,
		Labels:                                 b.Labels,
		ServiceAccount:                         b.ServiceAccount,
		KmsKeyName:                             b.KmsKeyName,
		NpmrcEnvironmentVariablesSecretVersion: b.NpmrcEnvironmentVariablesSecretVersion,
		GitRemoteSettings:                      b.GitRemoteSettings,
		WorkspaceCompilationOverrides:          b.WorkspaceCompilationOverrides,
		ContainingFolder:                       b.ContainingFolder,
		EndUserAuthConfig:                      b.EndUserAuthConfig,
	}
}

// decodeBody reads the request body into v like Google's JSON parser: known
// fields only, in JSON or proto spelling, and an empty body is an empty
// message. It writes a 400 and returns false for anything else.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "reading request body: "+err.Error()))
		return false
	}

	if len(raw) == 0 {
		return true
	}

	if err := unmarshalStrict(raw, v); err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "Invalid JSON payload received. "+err.Error()))
		return false
	}

	return true
}

// unmarshalStrict decodes the object raw into v and fails on a field v lacks.
func unmarshalStrict(raw []byte, v any) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}

	named := make(map[string]json.RawMessage, len(fields))
	for k, val := range fields {
		named[gcprest.JSONName(k)] = val
	}

	out, err := json.Marshal(named)
	if err != nil {
		return err
	}

	dec := json.NewDecoder(bytes.NewReader(out))
	dec.DisallowUnknownFields()

	return dec.Decode(v)
}

func (h *Handler) createRepository(w http.ResponseWriter, r *http.Request, rt *route) {
	var body repositoryBody
	if !decodeBody(w, r, &body) {
		return
	}

	id := r.URL.Query().Get("repositoryId")

	repo, err := h.db.CreateRepository(r.Context(), body.toConfig(rt.project, rt.location, id))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, repositoryJSON(repo))
}

func (h *Handler) getRepository(w http.ResponseWriter, r *http.Request, rt *route) {
	repo, err := h.db.GetRepository(r.Context(), rt.project, rt.location, rt.repo)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, repositoryJSON(repo))
}

func (h *Handler) listRepositories(w http.ResponseWriter, r *http.Request, rt *route) {
	q, ok := decodeListQuery(w, r)
	if !ok {
		return
	}

	var (
		page []dfdriver.Repository
		next string
		err  error
	)

	if q == (dfdriver.ListQuery{}) {
		page, err = h.db.ListRepositories(r.Context(), rt.project, rt.location)
	} else {
		page, next, err = h.db.ListRepositoriesPage(r.Context(), rt.project, rt.location, &q)
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	items := make([]map[string]any, 0, len(page))
	for i := range page {
		items = append(items, repositoryJSON(&page[i]))
	}

	out := map[string]any{"repositories": items}
	if next != "" {
		out["nextPageToken"] = next
	}

	gcprest.WriteJSON(w, http.StatusOK, out)
}

// decodeListQuery reads the query parameters of repositories.list.
func decodeListQuery(w http.ResponseWriter, r *http.Request) (dfdriver.ListQuery, bool) {
	values := r.URL.Query()
	q := dfdriver.ListQuery{PageToken: values.Get("pageToken"), OrderBy: values.Get("orderBy")}

	raw := values.Get("pageSize")
	if raw == "" {
		return q, true
	}

	size, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageSize: "+raw))
		return q, false
	}

	q.PageSize = int(size)

	return q, true
}

func (h *Handler) patchRepository(w http.ResponseWriter, r *http.Request, rt *route) {
	var body repositoryBody
	if !decodeBody(w, r, &body) {
		return
	}

	repo, err := h.db.PatchRepository(
		r.Context(),
		body.toConfig(rt.project, rt.location, rt.repo),
		parseMask(r.URL.Query().Get("updateMask")),
	)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, repositoryJSON(repo))
}

func (h *Handler) deleteRepository(w http.ResponseWriter, r *http.Request, rt *route) {
	if err := h.db.DeleteRepository(r.Context(), rt.project, rt.location, rt.repo); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcpiam.DeletePolicies(r.Context(), h.iam, policyName(rt))
	gcprest.WriteJSON(w, http.StatusOK, map[string]any{})
}

// repositoryJSON renders a repository as dataform/v1beta1 wire JSON. Zero-value
// fields are omitted, matching the real API, so an unset field never drifts
// against a Terraform config that also leaves it unset. The nested blocks are
// emitted as stored.
func repositoryJSON(repo *dfdriver.Repository) map[string]any {
	m := map[string]any{"name": repoResourceName(repo.Project, repo.Location, repo.ID)}

	if repo.CreateTime != "" {
		m["createTime"] = repo.CreateTime
	}

	if repo.DisplayName != "" {
		m["displayName"] = repo.DisplayName
	}

	if len(repo.Labels) > 0 {
		m["labels"] = repo.Labels
	}

	if repo.ServiceAccount != "" {
		m["serviceAccount"] = repo.ServiceAccount
	}

	if repo.KmsKeyName != "" {
		m["kmsKeyName"] = repo.KmsKeyName
	}

	if repo.NpmrcEnvironmentVariablesSecretVersion != "" {
		m["npmrcEnvironmentVariablesSecretVersion"] = repo.NpmrcEnvironmentVariablesSecretVersion
	}

	if len(repo.GitRemoteSettings) > 0 {
		m["gitRemoteSettings"] = gitRemoteJSON(repo)
	}

	if len(repo.WorkspaceCompilationOverrides) > 0 {
		m["workspaceCompilationOverrides"] = repo.WorkspaceCompilationOverrides
	}

	if repo.ContainingFolder != "" {
		m["containingFolder"] = repo.ContainingFolder
	}

	if len(repo.EndUserAuthConfig) > 0 {
		m["endUserAuthConfig"] = repo.EndUserAuthConfig
	}

	if repo.KMSKeyVersionName != "" {
		m["dataEncryptionState"] = map[string]string{"kmsKeyVersionName": repo.KMSKeyVersionName}
	}

	return m
}

// gitRemoteJSON is the stored Git settings with effectiveDefaultBranch.
func gitRemoteJSON(repo *dfdriver.Repository) any {
	var settings map[string]any
	if repo.EffectiveDefaultBranch == "" || json.Unmarshal(repo.GitRemoteSettings, &settings) != nil || settings == nil {
		return repo.GitRemoteSettings
	}

	settings["effectiveDefaultBranch"] = repo.EffectiveDefaultBranch

	return settings
}

// parseMask splits a comma-separated updateMask query param into field paths.
func parseMask(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))

	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}

	return out
}
