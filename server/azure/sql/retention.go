package sql

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	subSTR = "backupShortTermRetentionPolicies"
	subLTR = "backupLongTermRetentionPolicies"
)

// retentionProps is the union of the short- and long-term policy properties.
type retentionProps struct {
	RetentionDays             int    `json:"retentionDays,omitempty"`
	DiffBackupIntervalInHours int    `json:"diffBackupIntervalInHours,omitempty"`
	WeeklyRetention           string `json:"weeklyRetention,omitempty"`
	MonthlyRetention          string `json:"monthlyRetention,omitempty"`
	YearlyRetention           string `json:"yearlyRetention,omitempty"`
	WeekOfYear                int    `json:"weekOfYear,omitempty"`
	ConnectionType            string `json:"connectionType,omitempty"`
}

type policyBody struct {
	Properties retentionProps `json:"properties"`
}

// serveSingletonPolicy routes a modeled singleton collection or its "default"
// item: GET lists or reads, PUT and PATCH write through write, and DELETE is
// not part of the API. get returns the current properties, write the stored ones.
func serveSingletonPolicy(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, name string,
	get func() (retentionProps, error), write policyWriter,
) {
	switch {
	case name != "" && !strings.EqualFold(name, singletonDefault):
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "policy "+name+" not found"))
		return
	case name == "" && r.Method != http.MethodGet:
		writeMethodNotAllowed(w)
		return
	}

	var (
		cur retentionProps
		err error
	)

	switch r.Method {
	case http.MethodGet:
		cur, err = get()
	case http.MethodPut, http.MethodPatch:
		var body policyBody
		if !azurearm.DecodeJSON(w, r, &body) {
			return
		}

		cur, err = write(&body.Properties, r.Method == http.MethodPatch)
	default:
		writeMethodNotAllowed(w)
		return
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	id := strings.TrimSuffix(r.URL.Path, "/")
	if name == "" {
		item := singletonEnvelope(id+"/"+singletonDefault, singletonDefault, rp, cur)
		azurearm.WriteJSON(w, http.StatusOK, map[string]any{"value": []any{item}})

		return
	}

	azurearm.WriteJSON(w, http.StatusOK, singletonEnvelope(id, singletonDefault, rp, cur))
}

// policyWriter stores in and returns the result. A patch keeps the stored value
// of every field in leaves out.
type policyWriter func(in *retentionProps, patch bool) (retentionProps, error)

// serveRetention answers databases/{d}/backup{Short,Long}TermRetentionPolicies.
func (h *Handler) serveRetention(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	ret, ok := h.db.(rdsdriver.DatabaseRetentionPolicies)
	patches, canPatch := h.db.(rdsdriver.DatabaseRetentionPatches)

	if !ok || (r.Method == http.MethodPatch && !canPatch) {
		writeUnsupported(w, rp.SubResourceAction)
		return
	}

	ctx, server, db := r.Context(), rp.ResourceName, rp.SubResourceName

	if strings.EqualFold(rp.SubResourceAction, subSTR) {
		serveSingletonPolicy(w, r, rp, rp.Rest, func() (retentionProps, error) {
			return strProps(ret.GetShortTermRetention(ctx, server, db))
		}, func(in *retentionProps, patch bool) (retentionProps, error) {
			p := &rdsdriver.ShortTermRetentionPolicy{Server: server, Database: db,
				RetentionDays: in.RetentionDays, DiffBackupIntervalInHours: in.DiffBackupIntervalInHours}
			if patch {
				return strProps(patches.PatchShortTermRetention(ctx, p))
			}

			return strProps(ret.SetShortTermRetention(ctx, p))
		})

		return
	}

	serveSingletonPolicy(w, r, rp, rp.Rest, func() (retentionProps, error) {
		return ltrProps(ret.GetLongTermRetention(ctx, server, db))
	}, func(in *retentionProps, patch bool) (retentionProps, error) {
		p := &rdsdriver.LongTermRetentionPolicy{Server: server, Database: db,
			WeeklyRetention: in.WeeklyRetention, MonthlyRetention: in.MonthlyRetention,
			YearlyRetention: in.YearlyRetention, WeekOfYear: in.WeekOfYear}
		if patch {
			return ltrProps(patches.PatchLongTermRetention(ctx, p))
		}

		return ltrProps(ret.SetLongTermRetention(ctx, p))
	})
}

// serveConnectionPolicy answers servers/{s}/connectionPolicies[/default].
func (h *Handler) serveConnectionPolicy(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	cp, ok := h.db.(rdsdriver.ServerConnectionPolicies)
	if !ok {
		writeUnsupported(w, subConnectionPolicies)
		return
	}

	ctx, server := r.Context(), rp.ResourceName

	serveSingletonPolicy(w, r, rp, rp.SubResourceName, func() (retentionProps, error) {
		v, err := cp.GetConnectionPolicy(ctx, server)
		return retentionProps{ConnectionType: v}, err
	}, func(in *retentionProps, patch bool) (retentionProps, error) {
		if patch && in.ConnectionType == "" {
			v, err := cp.GetConnectionPolicy(ctx, server)
			return retentionProps{ConnectionType: v}, err
		}

		v, err := cp.SetConnectionPolicy(ctx, server, in.ConnectionType)

		return retentionProps{ConnectionType: v}, err
	})
}

func strProps(p *rdsdriver.ShortTermRetentionPolicy, err error) (retentionProps, error) {
	if err != nil {
		return retentionProps{}, err
	}

	return retentionProps{RetentionDays: p.RetentionDays, DiffBackupIntervalInHours: p.DiffBackupIntervalInHours}, nil
}

func ltrProps(p *rdsdriver.LongTermRetentionPolicy, err error) (retentionProps, error) {
	if err != nil {
		return retentionProps{}, err
	}

	return retentionProps{WeeklyRetention: p.WeeklyRetention, MonthlyRetention: p.MonthlyRetention,
		YearlyRetention: p.YearlyRetention, WeekOfYear: p.WeekOfYear}, nil
}
