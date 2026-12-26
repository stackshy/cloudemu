package firestore

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// commitRequest mirrors the subset of Firestore's CommitRequest we accept.
type commitRequest struct {
	Writes      []writeOp `json:"writes"`
	Transaction string    `json:"transaction,omitempty"`
}

// writeOp mirrors google.firestore.v1.Write: exactly one of update, delete or
// the legacy transform.
type writeOp struct {
	Update           *document          `json:"update,omitempty"`
	Delete           string             `json:"delete,omitempty"`
	Transform        *documentTransform `json:"transform,omitempty"`
	CurrentDocument  *precondition      `json:"currentDocument,omitempty"`
	UpdateTransforms []fieldTransform   `json:"updateTransforms,omitempty"`
	UpdateMask       *struct {
		FieldPaths []string `json:"fieldPaths"`
	} `json:"updateMask,omitempty"`
}

// documentTransform is the standalone (deprecated but served) Write.transform.
type documentTransform struct {
	Document        string           `json:"document"`
	FieldTransforms []fieldTransform `json:"fieldTransforms"`
}

// target returns the document resource name a write applies to.
func (op *writeOp) target() string {
	switch {
	case op.Update != nil:
		return op.Update.Name
	case op.Transform != nil:
		return op.Transform.Document
	default:
		return op.Delete
	}
}

// validateContents checks the fields and transforms a write carries.
func (h *Handler) validateContents(op *writeOp) *apiError {
	switch {
	case op.Update != nil:
		if aerr := h.validateDocument(fieldsToMap(op.Update.Fields)); aerr != nil {
			return aerr
		}

		return h.validateTransforms(op.UpdateTransforms)
	case op.Transform != nil:
		if len(op.Transform.FieldTransforms) == 0 {
			return invalidArgument("a transform must list at least one field transform")
		}

		return h.validateTransforms(op.Transform.FieldTransforms)
	default:
		return nil
	}
}

type commitResponse struct {
	WriteResults []writeResult `json:"writeResults,omitempty"`
	CommitTime   string        `json:"commitTime"`
}

type writeResult struct {
	UpdateTime       string  `json:"updateTime,omitempty"`
	TransformResults []value `json:"transformResults,omitempty"`
}

// stagedWrite is one document write held in the commit's working set before it
// is persisted: a put carries the computed item; a delete carries only its
// target. table is the full parent-path namespace.
type stagedWrite struct {
	table    string
	id       string
	item     map[string]any // the item to put; nil when isDelete
	isDelete bool
}

// stageKey uniquely names a document across collections for the commit overlay.
func stageKey(table, id string) string { return table + "\x00" + id }

// commit handles POST .../documents:commit, the atomic write endpoint. A
// `transaction` token must be one this server issued and has not yet resolved;
// the documents it read are checked for conflicting writes before anything is
// applied.
//
// Phase 1 validates every write against a working overlay and computes each
// resulting item without persisting; phase 2 applies them, so a failure on
// write N leaves writes 1..N-1 unpersisted, matching real Firestore.
func (h *Handler) commit(w http.ResponseWriter, r *http.Request, base string) {
	var req commitRequest

	if !decodeJSON(w, r, &req) {
		return
	}

	scope := requestScope(base)
	if aerr := checkWriteNames(scope, req.Writes); aerr != nil {
		aerr.write(w)
		return
	}

	h.commitMu.Lock()
	defer h.commitMu.Unlock()

	if req.Transaction != "" && !h.txns.open(req.Transaction, scope.namespacePrefix()) {
		errUnknownTransaction().write(w)
		return
	}

	// The transaction is terminal after this attempt either way: the SDK's
	// RunTransaction begins a new one to retry.
	reads := h.txns.reads(req.Transaction)
	h.txns.end(req.Transaction)

	if !h.checkTransactionConflict(w, r, reads) {
		return
	}

	now := h.commitTime()
	nowStr := now.Format(time.RFC3339Nano)
	out := commitResponse{CommitTime: nowStr}

	overlay := make(map[string]*stagedWrite, len(req.Writes))
	order := make([]string, 0, len(req.Writes))

	for i := range req.Writes {
		sw, result, aerr := h.stage(r.Context(), &req.Writes[i], now, overlay)
		if aerr != nil {
			aerr.write(w)
			return
		}

		out.WriteResults = append(out.WriteResults, result)
		order = trackStaged(order, overlay, sw)
	}

	if err := h.applyStaged(r.Context(), order, overlay); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, out)
}

type batchWriteRequest struct {
	Writes []writeOp `json:"writes"`
}

type batchWriteResponse struct {
	WriteResults []writeResult `json:"writeResults,omitempty"`
	Status       []rpcStatus   `json:"status,omitempty"`
}

// batchWrite handles POST .../documents:batchWrite. Writes are independent:
// each succeeds or fails on its own, reported in the matching status entry. A
// request naming one document twice is rejected whole.
func (h *Handler) batchWrite(w http.ResponseWriter, r *http.Request, base string) {
	var req batchWriteRequest

	if !decodeJSON(w, r, &req) {
		return
	}

	if aerr := checkWriteNames(requestScope(base), req.Writes); aerr != nil {
		aerr.write(w)
		return
	}

	seen := make(map[string]bool, len(req.Writes))

	for i := range req.Writes {
		name := req.Writes[i].target()
		if seen[name] {
			invalidArgument("Cannot write to the same document more than once in a batch: " + name).write(w)
			return
		}

		seen[name] = true
	}

	h.commitMu.Lock()
	defer h.commitMu.Unlock()

	now := h.commitTime()
	out := batchWriteResponse{}

	for i := range req.Writes {
		result, aerr := h.applyOne(r.Context(), &req.Writes[i], now)
		if aerr != nil {
			out.WriteResults = append(out.WriteResults, writeResult{})
			out.Status = append(out.Status, aerr.rpc())

			continue
		}

		out.WriteResults = append(out.WriteResults, result)
		out.Status = append(out.Status, rpcStatus{})
	}

	writeJSON(w, http.StatusOK, out)
}

// applyOne stages and persists a single write.
func (h *Handler) applyOne(ctx context.Context, op *writeOp, now time.Time) (writeResult, *apiError) {
	overlay := map[string]*stagedWrite{}

	sw, result, aerr := h.stage(ctx, op, now, overlay)
	if aerr != nil {
		return writeResult{}, aerr
	}

	order := trackStaged(nil, overlay, sw)
	if err := h.applyStaged(ctx, order, overlay); err != nil {
		return writeResult{}, errFromDriver(err)
	}

	return result, nil
}

// stage validates one write and computes its effect against the overlay.
func (h *Handler) stage(
	ctx context.Context, op *writeOp, now time.Time, overlay map[string]*stagedWrite,
) (*stagedWrite, writeResult, *apiError) {
	p, id, err := splitDocumentName(op.target())
	if err != nil {
		return nil, writeResult{}, invalidArgument(err.Error())
	}

	if op.Delete == "" {
		if aerr := validateDocumentPath(p.collection, id); aerr != nil {
			return nil, writeResult{}, aerr
		}
	}

	if aerr := h.validateContents(op); aerr != nil {
		return nil, writeResult{}, aerr
	}

	existing, exists, gerr := h.stagedExisting(ctx, overlay, p.tableKey(), id)
	if gerr != nil {
		return nil, writeResult{}, errFromDriver(gerr)
	}

	if aerr := checkPrecondition(op.CurrentDocument, exists, existingUpdateTime(existing), op.target()); aerr != nil {
		return nil, writeResult{}, aerr
	}

	sw := &stagedWrite{table: p.tableKey(), id: id}

	switch {
	case op.Update != nil:
		body := fieldsToMap(op.Update.Fields)
		body[fieldID] = id
		sw.item = mergeUpdateBase(existing, body, id, op)

		return sw.stamped(existing, op.UpdateTransforms, now)
	case op.Transform != nil:
		sw.item = mergeMasked(existing, nil, id, nil)

		return sw.stamped(existing, op.Transform.FieldTransforms, now)
	default:
		sw.isDelete = true

		return sw, writeResult{UpdateTime: now.Format(time.RFC3339Nano)}, nil
	}
}

// stamped applies the field transforms and commit timestamps to a staged put.
func (sw *stagedWrite) stamped(
	existing map[string]any, transforms []fieldTransform, now time.Time,
) (*stagedWrite, writeResult, *apiError) {
	result := writeResult{UpdateTime: now.Format(time.RFC3339Nano)}
	if len(transforms) > 0 {
		result.TransformResults = applyTransforms(sw.item, existing, transforms, now)
	}

	stampTimes(sw.item, existing, now)

	return sw, result, nil
}

// errFromDriver converts a driver error to its Firestore wire form.
func errFromDriver(err error) *apiError {
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		return &apiError{http.StatusNotFound, statusNotFound, msg}
	case cerrors.IsAlreadyExists(err):
		return &apiError{http.StatusConflict, statusAlreadyExists, msg}
	case cerrors.IsInvalidArgument(err):
		return invalidArgument(msg)
	case cerrors.IsFailedPrecondition(err):
		return &apiError{http.StatusBadRequest, statusFailedPrecondition, msg}
	default:
		return &apiError{http.StatusInternalServerError, statusInternal, msg}
	}
}

// requestScope is the project and database an action URL addresses.
func requestScope(base string) firestorePath {
	p, _ := parseFirestorePath(base) // the database gate has checked the path
	return p
}

// checkNames rejects a document name outside the request's project and database.
func checkNames(scope firestorePath, names ...string) *apiError {
	for _, name := range names {
		p, _, err := splitDocumentName(name)
		if err != nil {
			return invalidArgument(err.Error())
		}

		if p.namespacePrefix() != scope.namespacePrefix() {
			return invalidArgument(fmt.Sprintf("Resource name %q does not belong to database %q.",
				name, "projects/"+scope.project+"/databases/"+scope.database))
		}
	}

	return nil
}

func checkWriteNames(scope firestorePath, writes []writeOp) *apiError {
	for i := range writes {
		if aerr := checkNames(scope, writes[i].target()); aerr != nil {
			return aerr
		}
	}

	return nil
}

// databaseRegistry is implemented by a backing store that tracks which named
// databases exist.
type databaseRegistry interface {
	RegisterDatabase(project, database string)
	DropDatabase(project, database string)
	DatabaseExists(project, database string) bool
}

// checkDatabase rejects a data-plane request against a database that was never
// created.
func (h *Handler) checkDatabase(w http.ResponseWriter, path string) bool {
	reg, ok := h.db.(databaseRegistry)
	if !ok {
		return true
	}

	parts := strings.Split(strings.TrimPrefix(path, "/v1/"), "/")

	const minParts = 4 // projects/{p}/databases/{db}
	if len(parts) < minParts || parts[0] != segProjects || parts[2] != segDatabases {
		return true
	}

	database, _, _ := strings.Cut(parts[3], ":")
	if reg.DatabaseExists(parts[1], database) {
		return true
	}

	writeError(w, http.StatusNotFound, statusNotFound,
		"The database "+database+" does not exist for project "+parts[1])

	return false
}
