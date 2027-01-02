package backupdr

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	bdrdriver "github.com/stackshy/cloudemu/v2/services/backupdr/driver"
)

const (
	defaultPageSize = 500
	maxPageSize     = 500

	paramValidateOnly = "validateOnly"
	paramForce        = "force"
	paramAllowMissing = "allowMissing"
	paramEtag         = "etag"
	paramUpdateMask   = "updateMask"
)

// createVault handles POST .../backupVaults?backupVaultId=. The id comes only
// from the query param, as Google requires it there. validateOnly runs every
// check without storing the vault.
func (h *Handler) createVault(w http.ResponseWriter, r *http.Request, rt route) {
	in, ok := decodeVault(w, r)
	if !ok {
		return
	}

	validateOnly, ok := boolParam(w, r, paramValidateOnly)
	if !ok {
		return
	}

	cfg := in.toConfig(rt.project, rt.location, r.URL.Query().Get(vaultIDParam))
	cfg.ValidateOnly = validateOnly
	cfg.RequestID = r.URL.Query().Get("requestId")

	v, op, err := h.db.CreateBackupVault(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeVaultOperation(w, r, op, v)
}

// getVault handles GET .../backupVaults/{id}. BASIC and FULL render identically for a vault with no data sources.
func (h *Handler) getVault(w http.ResponseWriter, r *http.Request, rt route) {
	v, err := h.db.GetBackupVault(r.Context(), rt.project, rt.location, rt.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeResponse(w, r, toVaultJSON(v))
}

// listVaults handles GET .../backupVaults, scoped to the request's project and
// location ("-" for every location). filter supports the AIP-160 equality
// subset parseFilter documents and orderBy the fields parseOrderBy documents
// (default: resource name ascending); an unsupported expression in either is
// 400 INVALID_ARGUMENT rather than being ignored.
func (h *Handler) listVaults(w http.ResponseWriter, r *http.Request, rt route) {
	q := r.URL.Query()

	size, err := gcplist.PageSize(q.Get("pageSize"), defaultPageSize)
	if err != nil {
		writeErr(w, err)
		return
	}

	clauses, err := parseFilter(q.Get("filter"))
	if err != nil {
		writeErr(w, err)
		return
	}

	field, desc, err := parseOrderBy(q.Get("orderBy"))
	if err != nil {
		writeErr(w, err)
		return
	}

	all, err := h.db.ListBackupVaults(r.Context(), rt.project, rt.location)
	if err != nil {
		writeErr(w, err)
		return
	}

	matched := make([]bdrdriver.BackupVault, 0, len(all))

	for i := range all {
		if matchesAll(&all[i], clauses) {
			matched = append(matched, all[i])
		}
	}

	pos, order := vaultOrder(field, desc)

	page, err := pagination.KeyedPage(matched, pos, order, q.Get("pageToken"), min(size, maxPageSize))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageToken"))
		return
	}

	items := make([]vaultJSON, 0, len(page.Items))
	for i := range page.Items {
		items = append(items, toVaultJSON(&page.Items[i]))
	}

	writeResponse(w, r, listJSON{BackupVaults: items, NextPageToken: page.NextPageToken})
}

// patchVault handles PATCH .../backupVaults/{id}?updateMask=. The mask is
// required; only masked fields change. A body etag, when present, must match
// the stored vault (409 ABORTED otherwise). force and forceUpdateAccessRestriction
// are checked and have no effect (there are no backup plans or data sources).
func (h *Handler) patchVault(w http.ResponseWriter, r *http.Request, rt route) {
	in, ok := decodeVault(w, r)
	if !ok {
		return
	}

	validateOnly, ok := boolParam(w, r, paramValidateOnly)
	if !ok {
		return
	}

	for _, param := range []string{paramForce, "forceUpdateAccessRestriction"} {
		if _, ok := boolParam(w, r, param); !ok {
			return
		}
	}
	cfg := in.toConfig(rt.project, rt.location, rt.name)
	cfg.Etag = in.Etag
	cfg.ValidateOnly = validateOnly
	cfg.RequestID = r.URL.Query().Get("requestId")

	v, op, err := h.db.UpdateBackupVault(r.Context(), cfg, parseMask(r.URL.Query().Get(paramUpdateMask)))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeVaultOperation(w, r, op, v)
}

// deleteVault handles DELETE .../backupVaults/{id}. force, allowMissing, etag
// and validateOnly are honored; ignoreBackupPlanReferences is checked and has no
// effect (there are no backup plans). The operation completes inline with a
// google.protobuf.Empty response, which the GAPIC client's
// DeleteBackupVaultOperation.Wait requires.
func (h *Handler) deleteVault(w http.ResponseWriter, r *http.Request, rt route) {
	if _, ok := boolParam(w, r, "ignoreBackupPlanReferences"); !ok {
		return
	}
	req := &bdrdriver.DeleteBackupVaultRequest{
		Project: rt.project, Location: rt.location, ID: rt.name,
		RequestID: r.URL.Query().Get("requestId"), Etag: r.URL.Query().Get(paramEtag),
	}

	flags := []struct {
		param string
		dst   *bool
	}{
		{paramForce, &req.Force},
		{paramAllowMissing, &req.AllowMissing},
		{paramValidateOnly, &req.ValidateOnly},
	}

	for _, f := range flags {
		v, ok := boolParam(w, r, f.param)
		if !ok {
			return
		}

		*f.dst = v
	}

	op, err := h.db.DeleteBackupVault(r.Context(), req)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeEmptyOperation(w, r, op)
}

// boolParam reads an optional boolean query parameter; a malformed value is a
// 400.
func boolParam(w http.ResponseWriter, r *http.Request, name string) (value, ok bool) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return false, true
	}

	v, err := strconv.ParseBool(raw)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonInvalidArgument, "invalid boolean for "+name+": "+raw))
		return false, false
	}

	return v, true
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

func decodeQuery(r *http.Request) error {
	q := r.URL.Query()
	if fields := q.Get("fields"); fields != "" {
		if _, err := gcprest.ParseFields(fields); err != nil {
			return cerrors.New(cerrors.InvalidArgument, err.Error())
		}
	}

	if r.Method != http.MethodGet || !q.Has("view") {
		return nil
	}

	if err := parseView(q.Get("view")); err != nil {
		return cerrors.New(cerrors.InvalidArgument, err.Error())
	}

	return nil
}

var errInvalidView = errors.New("invalid view")

func parseView(view string) error {
	switch view {
	case "BACKUP_VAULT_VIEW_UNSPECIFIED", "BACKUP_VAULT_VIEW_BASIC", "BACKUP_VAULT_VIEW_FULL", "0", "1", "2":
		return nil
	default:
		return fmt.Errorf("%w %q", errInvalidView, view)
	}
}
