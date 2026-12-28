package synapse

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

// sqlPoolSetting is a setting every SQL pool has exactly one of.
type sqlPoolSetting struct {
	segment string // in the ARM path
	name    string // the only name it has
	set     func(ctx context.Context, h *Handler, rp *azurearm.ResourcePath, in sqlPoolSettingProps) (*driver.SQLPool, error)
	props   func(*driver.SQLPool) sqlPoolSettingProps
}

func sqlPoolSettings() []sqlPoolSetting {
	return []sqlPoolSetting{
		{
			segment: "transparentDataEncryption", name: "current",
			set: func(ctx context.Context, h *Handler, rp *azurearm.ResourcePath, in sqlPoolSettingProps) (*driver.SQLPool, error) {
				return h.synapse.SetSQLPoolEncryption(ctx, workspaceRef(rp), rp.SubResourceName, in.Status)
			},
			props: func(p *driver.SQLPool) sqlPoolSettingProps { return sqlPoolSettingProps{Status: p.Encryption} },
		},
		{
			segment: "geoBackupPolicies", name: "Default",
			set: func(ctx context.Context, h *Handler, rp *azurearm.ResourcePath, in sqlPoolSettingProps) (*driver.SQLPool, error) {
				return h.synapse.SetSQLPoolGeoBackup(ctx, workspaceRef(rp), rp.SubResourceName, in.State)
			},
			props: func(p *driver.SQLPool) sqlPoolSettingProps { return sqlPoolSettingProps{State: p.GeoBackup} },
		},
	}
}

// findSQLPoolSetting returns the setting a sqlPools/{p}/{setting} path names.
func findSQLPoolSetting(rp *azurearm.ResourcePath) (sqlPoolSetting, bool) {
	if strings.EqualFold(rp.SubResource, childSQLPools) {
		for _, s := range sqlPoolSettings() {
			if strings.EqualFold(rp.SubResourceAction, s.segment) {
				return s, true
			}
		}
	}

	return sqlPoolSetting{}, false
}

// serveSQLPoolSetting serves GET of the list, which holds the one setting,
// and GET and PUT of the setting.
func (h *Handler) serveSQLPoolSetting(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, s *sqlPoolSetting) {
	switch {
	case rp.Rest == "":
		if onlyGet(w, r) {
			pool, err := h.synapse.GetSQLPool(r.Context(), workspaceRef(rp), rp.SubResourceName)
			writeSQLPoolSetting(w, pool, err, func(p *driver.SQLPool) listEnvelope {
				return listEnvelope{Value: []any{s.toWire(p)}}
			})
		}
	case !strings.EqualFold(rp.Rest, s.name):
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", s.segment+" not found: "+rp.Rest)
	case r.Method == http.MethodPut:
		var req sqlPoolSettingRequest
		if !azurearm.DecodeJSON(w, r, &req) {
			return
		}

		pool, err := s.set(r.Context(), h, rp, req.Properties)
		writeSQLPoolSetting(w, pool, err, s.toWire)
	case r.Method == http.MethodGet:
		pool, err := h.synapse.GetSQLPool(r.Context(), workspaceRef(rp), rp.SubResourceName)
		writeSQLPoolSetting(w, pool, err, s.toWire)
	default:
		methodNotAllowed(w)
	}
}

// writeSQLPoolSetting answers with a setting of pool, or with err. The pool is
// the parent here, so a missing one is ParentResourceNotFound.
func writeSQLPoolSetting[R any](w http.ResponseWriter, pool *driver.SQLPool, err error, toWire func(*driver.SQLPool) R) {
	if cerrors.IsNotFound(err) {
		azurearm.WriteParentNotFound(w, err)
		return
	}

	writeResource(w, http.StatusOK, pool, err, toWire)
}

func (s *sqlPoolSetting) toWire(p *driver.SQLPool) sqlPoolSettingResponse {
	return sqlPoolSettingResponse{
		ID:         p.ID + "/" + s.segment + "/" + s.name,
		Name:       s.name,
		Type:       armTypeSQLPool + "/" + s.segment,
		Location:   p.Location,
		Properties: s.props(p),
	}
}
