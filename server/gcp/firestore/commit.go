package firestore

import (
	"net/http"
	"time"

	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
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

type commitResponse struct {
	WriteResults []writeResult `json:"writeResults"`
	CommitTime   string        `json:"commitTime"`
}

type writeResult struct {
	UpdateTime       string  `json:"updateTime,omitempty"`
	TransformResults []value `json:"transformResults,omitempty"`
}

// commit handles POST .../documents:commit, the atomic write endpoint.
func (h *Handler) commit(w http.ResponseWriter, r *http.Request, base string) {
	var req commitRequest

	if !decodeJSON(w, r, &req) {
		return
	}

	scope := requestScope(base)

	writes, aerr := driverWrites(scope, req.Writes)
	if aerr != nil {
		aerr.write(w)
		return
	}

	res, err := h.docs.Commit(r.Context(), dbdriver.FirestoreCommit{
		Project: scope.project, Database: scope.database, Transaction: req.Transaction, Writes: writes,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	out := commitResponse{CommitTime: wireTime(res.CommitTime)}
	for i := range res.Results {
		out.WriteResults = append(out.WriteResults, wireResult(res.CommitTime, &res.Results[i]))
	}

	writeJSON(w, http.StatusOK, out)
}

type batchWriteRequest struct {
	Writes []writeOp `json:"writes"`
}

type batchWriteResponse struct {
	WriteResults []writeResult `json:"writeResults"`
	Status       []rpcStatus   `json:"status"`
}

// batchWrite handles POST .../documents:batchWrite. Writes are independent:
// each succeeds or fails on its own, reported in the matching status entry.
func (h *Handler) batchWrite(w http.ResponseWriter, r *http.Request, base string) {
	var req batchWriteRequest

	if !decodeJSON(w, r, &req) {
		return
	}

	scope := requestScope(base)

	writes, aerr := driverWrites(scope, req.Writes)
	if aerr != nil {
		aerr.write(w)
		return
	}

	res, err := h.docs.BatchWrite(r.Context(), scope.project, scope.database, writes)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := batchWriteResponse{}

	for i := range res.Results {
		if err := res.Results[i].Err; err != nil {
			out.WriteResults = append(out.WriteResults, writeResult{})
			out.Status = append(out.Status, errFromDriver(err).rpc())

			continue
		}

		out.WriteResults = append(out.WriteResults, wireResult(res.CommitTime, &res.Results[i]))
		out.Status = append(out.Status, rpcStatus{})
	}

	writeJSON(w, http.StatusOK, out)
}

// driverWrites decodes the writes of a request, all of which must name
// documents of its database.
func driverWrites(scope firestorePath, ops []writeOp) ([]dbdriver.FirestoreWrite, *apiError) {
	out := make([]dbdriver.FirestoreWrite, len(ops))

	for i := range ops {
		op := &ops[i]
		if aerr := checkNames(scope, op.target()); aerr != nil {
			return nil, aerr
		}

		pc, aerr := op.CurrentDocument.driver()
		if aerr != nil {
			return nil, aerr
		}

		p, id, _ := splitDocumentName(op.target()) // validated by checkNames
		out[i] = dbdriver.FirestoreWrite{
			FirestoreDocument: dbdriver.FirestoreDocument{Collection: p.collection, ID: id}, Precondition: pc,
		}

		switch {
		case op.Update != nil:
			out[i].Fields = fieldsToMap(op.Update.Fields)
			out[i].Transforms = driverTransforms(op.UpdateTransforms)

			if op.UpdateMask != nil {
				out[i].Mask = fieldPaths(op.UpdateMask.FieldPaths)
			}
		case op.Transform != nil:
			out[i].Kind = dbdriver.FirestoreTransformOnly
			out[i].Transforms = driverTransforms(op.Transform.FieldTransforms)
		default:
			out[i].Kind = dbdriver.FirestoreDelete
		}
	}

	return out, nil
}

// driver decodes a precondition; a nil one stays nil.
func (pc *precondition) driver() (*dbdriver.FirestorePrecondition, *apiError) {
	if pc == nil {
		return nil, nil
	}

	out := &dbdriver.FirestorePrecondition{Exists: pc.Exists}

	if pc.UpdateTime != nil {
		t, err := time.Parse(time.RFC3339Nano, *pc.UpdateTime)
		if err != nil {
			return nil, invalidArgument("invalid updateTime precondition: " + *pc.UpdateTime)
		}

		out.UpdateTime = &t
	}

	return out, nil
}

// fieldPaths splits the field paths of a mask. The result is never nil: an
// empty mask is a mask.
func fieldPaths(paths []string) [][]string {
	out := make([][]string, len(paths))
	for i, p := range paths {
		out[i] = splitFieldPath(p)
	}

	return out
}

func wireResult(commitTime time.Time, res *dbdriver.FirestoreWriteResult) writeResult {
	out := writeResult{UpdateTime: wireTime(commitTime)}
	for _, v := range res.TransformResults {
		out.TransformResults = append(out.TransformResults, goValueToFirestore(v))
	}

	return out
}

func wireTime(t time.Time) string { return t.Format(time.RFC3339Nano) }

// writeDocument applies the one write of a document request. It writes the
// error response and returns nil when the write fails.
func (h *Handler) writeDocument(
	w http.ResponseWriter, r *http.Request, p firestorePath, write *dbdriver.FirestoreWrite,
) *dbdriver.FirestoreWriteResult {
	write.FirestoreDocument = dbdriver.FirestoreDocument{Collection: p.collection, ID: p.documentID}

	res, err := h.docs.Commit(r.Context(), dbdriver.FirestoreCommit{
		Project: p.project, Database: p.database, Writes: []dbdriver.FirestoreWrite{*write},
	})
	if err != nil {
		writeErr(w, err)
		return nil
	}

	return &res.Results[0]
}
