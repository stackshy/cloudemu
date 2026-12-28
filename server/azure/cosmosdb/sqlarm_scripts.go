package cosmosdb

// ARM control plane for SQL container scripts:
// .../containers/{c}/storedProcedures|triggers|userDefinedFunctions[/{name}].
// They share the provider store with the data plane's /sprocs, /triggers and
// /udfs, so a script created through either plane is visible in the other.

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// scriptItemDepth is {scriptSegment}/{name} under a container.
const scriptItemDepth = 2

// armScriptKind pairs an ARM script segment with its data-plane twin.
type armScriptKind struct {
	segment string // ARM collection segment, as real Azure spells it
	dataSeg string // data-plane segment (sprocs, triggers, udfs)
	kind    dbdriver.CosmosScriptKind
}

func armScriptFamily(seg string) (armScriptKind, bool) {
	switch strings.ToLower(seg) {
	case "storedprocedures":
		return armScriptKind{"storedProcedures", segSprocs, dbdriver.CosmosScriptStoredProcedure}, true
	case segTriggers:
		return armScriptKind{segTriggers, segTriggers, dbdriver.CosmosScriptTrigger}, true
	case "userdefinedfunctions":
		return armScriptKind{"userDefinedFunctions", segUDFs, dbdriver.CosmosScriptUDF}, true
	default:
		return armScriptKind{}, false
	}
}

// armList is the ARM list envelope.
type armList[T any] struct {
	Value []T `json:"value"`
}

type armScriptParams struct {
	Properties *struct {
		Resource *scriptBody `json:"resource"`
	} `json:"properties"`
}

type armScriptResource struct {
	ID               string `json:"id"`
	Body             string `json:"body"`
	TriggerType      string `json:"triggerType,omitempty"`
	TriggerOperation string `json:"triggerOperation,omitempty"`
	RID              string `json:"_rid,omitempty"`
	TS               int64  `json:"_ts,omitempty"`
	ETag             string `json:"_etag,omitempty"`
}

type armScriptResults struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	Properties struct {
		Resource armScriptResource `json:"resource"`
	} `json:"properties"`
}

func (a *ARMHandler) serveScripts(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, t *sqlTarget) {
	fam, _ := armScriptFamily(t.scriptSeg)
	table := qualify(rp.ResourceName, t.db, t.container)

	if _, err := a.h.db.DescribeTable(r.Context(), table); err != nil {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, "sql container "+t.container+" not found"))
		return
	}

	if t.kind == kindScriptList {
		if r.Method != http.MethodGet {
			azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
			return
		}

		scripts := a.h.db.Meta().ListScripts(table, fam.kind)
		out := make([]armScriptResults, 0, len(scripts))

		for i := range scripts {
			out = append(out, a.renderScript(rp, t, fam, &scripts[i]))
		}

		azurearm.WriteJSON(w, http.StatusOK, armList[armScriptResults]{Value: out})

		return
	}

	switch r.Method {
	case http.MethodPut:
		a.putScript(w, r, rp, t, fam)
	case http.MethodGet:
		sc, err := a.h.db.Meta().GetScript(table, fam.kind, t.script)
		if err != nil {
			azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, fam.segment+" "+t.script+" not found"))
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, a.renderScript(rp, t, fam, &sc))
	case http.MethodDelete:
		_ = a.h.db.Meta().DeleteScript(table, fam.kind, t.script)

		w.WriteHeader(http.StatusNoContent)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (a *ARMHandler) putScript(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, t *sqlTarget, fam armScriptKind) {
	var body armScriptParams
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if body.Properties == nil || body.Properties.Resource == nil {
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "properties.resource is required"))
		return
	}

	res := body.Properties.Resource
	if res.ID != t.script {
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "properties.resource.id must match the resource name "+t.script))

		return
	}

	sc, _, err := a.h.db.Meta().PutScript(qualify(rp.ResourceName, t.db, t.container), fam.kind, &dbdriver.CosmosScript{
		ID: res.ID, Body: res.Body, TriggerType: res.TriggerType, TriggerOperation: res.TriggerOperation,
	}, dbdriver.CosmosScriptUpsert)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, a.renderScript(rp, t, fam, &sc))
}

func (a *ARMHandler) renderScript(
	rp *azurearm.ResourcePath, t *sqlTarget, fam armScriptKind, sc *dbdriver.CosmosScript,
) armScriptResults {
	table := qualify(rp.ResourceName, t.db, t.container)
	doc := a.h.scriptDocument(table, fam.dataSeg, sc)
	rid, _ := doc[sysRID].(string)
	etag, _ := doc[sysEtag].(string)

	out := armScriptResults{
		ID:   armChildResourceID(rp, t.db, t.container, a.spec) + "/" + fam.segment + "/" + sc.ID,
		Name: sc.ID,
		Type: typeSQLContainer + "/" + fam.segment,
	}
	out.Properties.Resource = armScriptResource{
		ID: sc.ID, Body: sc.Body, TriggerType: sc.TriggerType, TriggerOperation: sc.TriggerOperation,
		RID: rid, TS: sc.TS, ETag: etag,
	}

	return out
}
