package cosmosdb

// Partial document update (PATCH .../docs/{id}). The request body carries up
// to ten JSON Patch style operations (add, set, replace, remove, incr, move)
// and an optional SQL condition ("FROM c WHERE ..."); see
// https://learn.microsoft.com/azure/cosmos-db/partial-document-update.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/cosmossql"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

const maxPatchOperations = 10

type patchOperation struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	From  string          `json:"from,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
}

type patchRequest struct {
	Condition  string           `json:"condition,omitempty"`
	Operations []patchOperation `json:"operations"`
}

// Patch operation types.
const (
	patchAdd     = "add"
	patchSet     = "set"
	patchReplace = "replace"
	patchIncr    = "incr"
	patchRemove  = "remove"
	patchMove    = "move"
)

// errDocumentTooLarge marks a write whose resulting document exceeds the
// item size limit; writeErr maps it to 413.
var errDocumentTooLarge = errors.New("document exceeds the maximum item size")

// checkDocumentSize rejects a patched document larger than maxDocumentBytes.
func checkDocumentSize(doc map[string]any) error {
	raw, err := json.Marshal(doc)
	if err != nil {
		return patchInvalid("The patched document is not valid JSON.")
	}

	if len(raw) > maxDocumentBytes {
		return errDocumentTooLarge
	}

	return nil
}

func patchInvalid(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

// patchDocumentRequest serves the PATCH case of documentResource.
func (h *Handler) patchDocumentRequest(
	w http.ResponseWriter, r *http.Request, coll string, cfg *dbdriver.TableConfig, keyMap map[string]any,
) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	var req patchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "BadRequest", "invalid JSON: "+err.Error())
		return
	}

	item, etag, err := h.patchDocument(r.Context(), coll, cfg, keyMap, &req, ifMatch(r))
	if err != nil {
		writeErr(w, err)
		return
	}

	h.addSystemProps(item, newDocLocation(coll, cfg))
	w.Header().Set("ETag", etag)
	writeJSON(w, http.StatusOK, item)
}

// patchDocument applies the operations to the stored document under the
// container's write lock. Every check (existence, If-Match, condition,
// operation validity) runs before anything is written, so a rejected patch
// leaves the document unchanged.
func (h *Handler) patchDocument(
	ctx context.Context, coll string, cfg *dbdriver.TableConfig, keyMap map[string]any, req *patchRequest, ifMatchTag string,
) (doc map[string]any, etag string, err error) {
	if len(req.Operations) == 0 {
		return nil, "", patchInvalid("The patch request must contain at least one operation.")
	}

	if len(req.Operations) > maxPatchOperations {
		return nil, "", patchInvalid("The number of patch operations can't exceed %d.", maxPatchOperations)
	}

	unlock := h.writeMu.lock(coll)
	defer unlock()

	existing, gerr := h.db.GetItem(ctx, coll, keyMap)
	if gerr != nil || h.attrs.expired(coll, cfg, existing) {
		return nil, "", cerrors.New(cerrors.NotFound, "Entity with the specified id does not exist in the system.")
	}

	if cerr := checkIfMatch(ifMatchTag, existing); cerr != nil {
		return nil, "", cerr
	}

	if cerr := checkPatchCondition(req.Condition, existing); cerr != nil {
		return nil, "", cerr
	}

	doc, err = h.patchedDocument(ctx, coll, cfg, existing, req.Operations)
	if err != nil {
		return nil, "", err
	}

	etag = h.stampWrite(doc)

	if perr := h.db.PutItem(ctx, coll, doc); perr != nil {
		return nil, "", perr
	}

	h.attrs.recordWrite(coll, cfg, doc)

	return doc, etag, nil
}

// patchedDocument applies ops to a copy of existing and checks the result
// against the item size limit and the container's unique keys.
func (h *Handler) patchedDocument(
	ctx context.Context, coll string, cfg *dbdriver.TableConfig, existing map[string]any, ops []patchOperation,
) (map[string]any, error) {
	doc, _ := copyJSONValue(existing).(map[string]any)

	for i := range ops {
		if err := applyPatchOperation(doc, &ops[i], cfg); err != nil {
			return nil, err
		}
	}

	if err := checkDocumentSize(doc); err != nil {
		return nil, err
	}

	if err := h.checkUniqueKeys(ctx, coll, cfg, doc); err != nil {
		return nil, err
	}

	return doc, nil
}

// checkPatchCondition evaluates the optional "FROM c WHERE ..." predicate
// against the current document; a false predicate is a 412.
func checkPatchCondition(condition string, doc map[string]any) error {
	if strings.TrimSpace(condition) == "" {
		return nil
	}

	stmt, err := cosmossql.Parse("SELECT * "+condition, nil)
	if err != nil {
		return patchInvalid("The patch condition is invalid: %s", cerrors.Message(err))
	}

	matched, err := cosmosFilter([]map[string]any{doc}, stmt.Where)
	if err != nil {
		return patchInvalid("The patch condition is invalid: %s", cerrors.Message(err))
	}

	if len(matched) == 0 {
		return cerrors.New(cerrors.FailedPrecondition, "One of the specified pre-condition is not met.")
	}

	return nil
}

func applyPatchOperation(doc map[string]any, op *patchOperation, cfg *dbdriver.TableConfig) error {
	segs, err := parsePatchPath(op.Path)
	if err != nil {
		return err
	}

	if immutablePatchPath(segs, cfg) {
		return patchInvalid("Patch of the id or the partition key path '%s' is not allowed.", op.Path)
	}

	switch op.Op {
	case patchAdd, patchSet, patchReplace, patchIncr:
		return applyValueOperation(doc, op, segs)
	case patchRemove:
		_, rerr := removeAt(doc, segs, op.Path)

		return rerr
	case patchMove:
		return applyMove(doc, op, segs, cfg)
	default:
		return patchInvalid("Invalid patch operation type '%s'.", op.Op)
	}
}

func applyValueOperation(doc map[string]any, op *patchOperation, segs []string) error {
	if len(op.Value) == 0 {
		return patchInvalid("The patch operation '%s' on path '%s' requires a value.", op.Op, op.Path)
	}

	var value any
	if err := json.Unmarshal(op.Value, &value); err != nil {
		return patchInvalid("The value of patch operation on path '%s' is not valid JSON.", op.Path)
	}

	_, err := mutateAt(doc, segs, op.Path, func(parent any, last string) (any, error) {
		switch op.Op {
		case patchAdd:
			return addAt(parent, last, value, op.Path, true)
		case patchSet:
			return addAt(parent, last, value, op.Path, false)
		case patchReplace:
			return replaceAt(parent, last, value, op.Path)
		default:
			return incrementAt(parent, last, value, op.Path)
		}
	})

	return err
}

func applyMove(doc map[string]any, op *patchOperation, segs []string, cfg *dbdriver.TableConfig) error {
	fromSegs, err := parsePatchPath(op.From)
	if err != nil {
		return err
	}

	if immutablePatchPath(fromSegs, cfg) {
		return patchInvalid("Patch of the id or the partition key path '%s' is not allowed.", op.From)
	}

	if strings.HasPrefix(op.Path+"/", op.From+"/") {
		return patchInvalid("The 'from' path '%s' can't be a prefix of the target path '%s'.", op.From, op.Path)
	}

	value, err := removeAt(doc, fromSegs, op.From)
	if err != nil {
		return err
	}

	_, err = mutateAt(doc, segs, op.Path, func(parent any, last string) (any, error) {
		return addAt(parent, last, value, op.Path, false)
	})

	return err
}

// parsePatchPath splits a JSON Pointer ("/a/b/0") into unescaped segments.
func parsePatchPath(pointer string) ([]string, error) {
	rest, ok := strings.CutPrefix(pointer, "/")
	if !ok || rest == "" {
		return nil, patchInvalid("The patch path '%s' is invalid.", pointer)
	}

	segs := strings.Split(rest, "/")
	for i, s := range segs {
		segs[i] = strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
	}

	return segs, nil
}

func immutablePatchPath(segs []string, cfg *dbdriver.TableConfig) bool {
	if len(segs) != 1 {
		return false
	}

	pkAttr := idAttr
	if cfg != nil && cfg.PartitionKey != "" {
		pkAttr = cfg.PartitionKey
	}

	return segs[0] == idAttr || segs[0] == pkAttr
}

// mutateAt walks to the object or array holding the last segment of segs and
// replaces it with fn's result, writing every level back so an array that
// grows or shrinks stays attached to its parent.
func mutateAt(node any, segs []string, path string, fn func(parent any, last string) (any, error)) (any, error) {
	if len(segs) == 1 {
		return fn(node, segs[0])
	}

	child, ok := childOf(node, segs[0])
	if !ok {
		return nil, patchInvalid("The patch path '%s' has a parent that doesn't exist.", path)
	}

	updated, err := mutateAt(child, segs[1:], path, fn)
	if err != nil {
		return nil, err
	}

	switch p := node.(type) {
	case map[string]any:
		p[segs[0]] = updated
	case []any:
		i, _ := strconv.Atoi(segs[0])
		p[i] = updated
	}

	return node, nil
}

func childOf(cur any, seg string) (any, bool) {
	switch c := cur.(type) {
	case map[string]any:
		v, ok := c[seg]

		return v, ok
	case []any:
		i, err := strconv.Atoi(seg)
		if err != nil || i < 0 || i >= len(c) {
			return nil, false
		}

		return c[i], true
	default:
		return nil, false
	}
}

// addAt writes value at last under parent and returns the new parent. For an
// array, insert adds the element at the index (shifting the rest; "-" or the
// length appends) while set overwrites the element at an existing index.
func addAt(parent any, last string, value any, path string, insert bool) (any, error) {
	switch p := parent.(type) {
	case map[string]any:
		p[last] = value

		return p, nil
	case []any:
		i, err := arrayInsertIndex(p, last, path)
		if err != nil {
			return nil, err
		}

		if !insert && i < len(p) {
			p[i] = value

			return p, nil
		}

		out := make([]any, 0, len(p)+1)
		out = append(out, p[:i]...)
		out = append(out, value)

		return append(out, p[i:]...), nil
	default:
		return nil, patchInvalid("The patch path '%s' doesn't point into an object or array.", path)
	}
}

func arrayInsertIndex(arr []any, seg, path string) (int, error) {
	if seg == "-" {
		return len(arr), nil
	}

	i, err := strconv.Atoi(seg)
	if err != nil || i < 0 || i > len(arr) {
		return 0, patchInvalid("The array index in patch path '%s' is out of range.", path)
	}

	return i, nil
}

func replaceAt(parent any, last string, value any, path string) (any, error) {
	if _, ok := childOf(parent, last); !ok {
		return nil, patchInvalid("The patch path '%s' for operation replace doesn't exist.", path)
	}

	switch p := parent.(type) {
	case map[string]any:
		p[last] = value
	case []any:
		i, _ := strconv.Atoi(last)
		p[i] = value
	}

	return parent, nil
}

func incrementAt(parent any, last string, value any, path string) (any, error) {
	delta, ok := numericValue(value)
	if !ok {
		return nil, patchInvalid("The value of the incr operation on path '%s' must be a number.", path)
	}

	cur, exists := childOf(parent, last)
	if !exists {
		return addAt(parent, last, value, path, false)
	}

	base, ok := numberOf(cur)
	if !ok {
		return nil, patchInvalid("The incr operation can't be applied to the non-numeric value at path '%s'.", path)
	}

	return replaceAt(parent, last, base+delta, path)
}

func numberOf(v any) (float64, bool) {
	if n, ok := v.(expr.Number); ok {
		return n.Float()
	}

	return numericValue(v)
}

// removeAt deletes the value at segs and returns it.
func removeAt(doc map[string]any, segs []string, path string) (any, error) {
	var removed any

	_, err := mutateAt(doc, segs, path, func(parent any, last string) (any, error) {
		v, ok := childOf(parent, last)
		if !ok {
			return nil, patchInvalid("The patch path '%s' for operation remove doesn't exist.", path)
		}

		removed = v

		if m, isMap := parent.(map[string]any); isMap {
			delete(m, last)

			return m, nil
		}

		arr, _ := parent.([]any)
		i, _ := strconv.Atoi(last)
		out := make([]any, 0, len(arr)-1)

		return append(append(out, arr[:i]...), arr[i+1:]...), nil
	})

	return removed, err
}

// copyJSONValue deep-copies the maps and slices of a decoded document so a
// patch never mutates the stored item before it is validated.
func copyJSONValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = copyJSONValue(val)
		}

		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = copyJSONValue(val)
		}

		return out
	default:
		return v
	}
}
