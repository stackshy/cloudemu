package cosmosdb

// Data-plane server-side scripts: stored procedures (/sprocs), triggers
// (/triggers) and user-defined functions (/udfs) under a container. They are
// stored and served like any other Cosmos resource; their JavaScript is not
// run (see https://learn.microsoft.com/rest/api/cosmos-db/stored-procedures).

import (
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// scriptFamily maps a data-plane path segment to its script kind and the
// name of the list envelope's array.
type scriptFamily struct {
	kind     dbdriver.CosmosScriptKind
	listName string
}

func scriptFamilyFor(seg string) (scriptFamily, bool) {
	switch seg {
	case segSprocs:
		return scriptFamily{dbdriver.CosmosScriptStoredProcedure, "StoredProcedures"}, true
	case segTriggers:
		return scriptFamily{dbdriver.CosmosScriptTrigger, "Triggers"}, true
	case segUDFs:
		return scriptFamily{dbdriver.CosmosScriptUDF, "UserDefinedFunctions"}, true
	default:
		return scriptFamily{}, false
	}
}

type scriptBody struct {
	ID               string `json:"id"`
	Body             string `json:"body"`
	TriggerType      string `json:"triggerType,omitempty"`
	TriggerOperation string `json:"triggerOperation,omitempty"`
}

// serveScripts routes /dbs/{db}/colls/{coll}/{sprocs|triggers|udfs}[/{id}].
// id is empty for the collection path.
func (h *Handler) serveScripts(w http.ResponseWriter, r *http.Request, table, seg, id string) {
	fam, _ := scriptFamilyFor(seg)

	if _, err := h.db.DescribeTable(r.Context(), table); err != nil {
		writeErr(w, err)
		return
	}

	if id == "" {
		h.scriptCollection(w, r, table, seg, fam)
		return
	}

	switch r.Method {
	case http.MethodGet:
		sc, err := h.db.Meta().GetScript(table, fam.kind, id)
		if err != nil {
			writeErr(w, err)
			return
		}

		h.writeScript(w, http.StatusOK, table, seg, &sc)
	case http.MethodPut:
		h.writeScriptRequest(w, r, table, seg, fam, id)
	case http.MethodDelete:
		if err := h.db.Meta().DeleteScript(table, fam.kind, id); err != nil {
			writeErr(w, err)
			return
		}

		w.WriteHeader(http.StatusNoContent)
	case http.MethodPost:
		writeErr(w, cerrors.New(cerrors.Unimplemented, "Executing server-side scripts is not supported by the emulator."))
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) scriptCollection(w http.ResponseWriter, r *http.Request, table, seg string, fam scriptFamily) {
	switch {
	case r.Method == http.MethodGet || (r.Method == http.MethodPost && isQuery(r)):
		if r.Method == http.MethodPost {
			_, _ = decodeQueryBody(w, r)
		}

		scripts := h.db.Meta().ListScripts(table, fam.kind)
		out := make([]map[string]any, 0, len(scripts))

		for i := range scripts {
			out = append(out, h.scriptDocument(table, seg, &scripts[i]))
		}

		writeJSON(w, http.StatusOK, map[string]any{sysRID: resourceRID(table), fam.listName: out, sysCount: len(out)})
	case r.Method == http.MethodPost:
		h.writeScriptRequest(w, r, table, seg, fam, "")
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// writeScriptRequest handles a create (POST, urlID empty, upsert when the
// is-upsert header is set) or a replace (PUT .../{urlID}).
func (h *Handler) writeScriptRequest(
	w http.ResponseWriter, r *http.Request, table, seg string, fam scriptFamily, urlID string,
) {
	var body scriptBody
	if !decodeJSON(w, r, &body) {
		return
	}

	mode := dbdriver.CosmosScriptCreate
	if isUpsert(r) {
		mode = dbdriver.CosmosScriptUpsert
	}

	if urlID != "" {
		mode = dbdriver.CosmosScriptReplace

		if body.ID != urlID {
			writeErr(w, cerrors.New(cerrors.InvalidArgument, "The id in the body must match the id in the request URI."))
			return
		}
	}

	sc, created, err := h.db.Meta().PutScript(table, fam.kind, &dbdriver.CosmosScript{
		ID: body.ID, Body: body.Body, TriggerType: body.TriggerType, TriggerOperation: body.TriggerOperation,
	}, mode)
	if err != nil {
		writeErr(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	h.writeScript(w, status, table, seg, &sc)
}

func (h *Handler) writeScript(w http.ResponseWriter, status int, table, seg string, sc *dbdriver.CosmosScript) {
	doc := h.scriptDocument(table, seg, sc)
	etag, _ := doc[sysEtag].(string)
	w.Header().Set("ETag", etag)
	writeJSON(w, status, doc)
}

func (*Handler) scriptDocument(table, seg string, sc *dbdriver.CosmosScript) map[string]any {
	loc := newDocLocation(table, nil)
	rid := encodeRID(sha256Prefix(table+"|"+seg+"|"+sc.ID, ridDocumentBytes))

	doc := map[string]any{
		idAttr:  sc.ID,
		"body":  sc.Body,
		sysRID:  rid,
		sysSelf: segDBs + "/" + resourceRID(loc.dbKey) + "/colls/" + resourceRID(table) + "/" + seg + "/" + rid + "/",
		sysEtag: `"` + rid + "-" + strconv.FormatInt(sc.Version, 10) + `"`,
		sysTS:   sc.TS,
	}

	if sc.TriggerType != "" {
		doc["triggerType"] = sc.TriggerType
		doc["triggerOperation"] = sc.TriggerOperation
	}

	return doc
}
