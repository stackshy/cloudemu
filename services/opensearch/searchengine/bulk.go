package searchengine

import (
	"bytes"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// Bulk operations.
const (
	opIndex  = "index"
	opCreate = "create"
	opUpdate = "update"
	opDelete = "delete"
)

// BulkResult is the answer to a bulk request. Each item is keyed by its
// operation.
type BulkResult struct {
	Took   int              `json:"took"`
	Errors bool             `json:"errors"`
	Items  []map[string]any `json:"items"`
}

type bulkAction struct {
	op, index, id string
	opts          WriteOptions
	source        []byte
}

// Bulk runs a newline-delimited bulk body. defaultIndex applies to the actions
// that name none. A failing action does not stop the others.
func (c *Cluster) Bulk(defaultIndex string, body []byte) (*BulkResult, error) {
	actions, err := parseBulk(defaultIndex, body)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	out := &BulkResult{Items: make([]map[string]any, 0, len(actions))}

	for i := range actions {
		a := &actions[i]

		item, failed := c.bulkItem(a)
		out.Errors = out.Errors || failed
		out.Items = append(out.Items, map[string]any{a.op: item})
	}

	return out, nil
}

// bulkWrite is a successful bulk item: a write result with its status.
type bulkWrite struct {
	*WriteResult
	HTTPStatus int `json:"status"`
}

func (c *Cluster) bulkItem(a *bulkAction) (item any, failed bool) {
	var (
		res *WriteResult
		err error
	)

	switch a.op {
	case opDelete:
		res, err = c.deleteDocument(a.index, a.id, a.opts)
	case opUpdate:
		res, err = c.updateDocument(a.index, a.id, a.source, a.opts)
	default:
		res, err = c.indexDocument(a.index, a.id, a.source, a.opts)
	}

	if err == nil {
		return bulkWrite{WriteResult: res, HTTPStatus: res.Status()}, false
	}

	e := &Error{Status: http.StatusInternalServerError, Type: "exception", Reason: err.Error()}
	errors.As(err, &e)

	out := map[string]any{metaIndex: a.index, fieldID: a.id, keyStatus: e.Status, keyError: e.Object()}
	if a.id == "" {
		out[fieldID] = nil
	}

	if t := c.docType(); t != "" {
		out["_type"] = t
	}

	return out, true
}

// parseBulk reads the whole body before anything runs, so a malformed line
// rejects the request.
func parseBulk(defaultIndex string, body []byte) ([]bulkAction, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, badRequest("parse_exception", "request body is required")
	}

	if body[len(body)-1] != '\n' {
		return nil, illegal("The bulk request must be terminated by a newline [\\n]")
	}

	lines := bytes.Split(body[:len(body)-1], []byte("\n"))

	var (
		out      []bulkAction
		problems []string
	)

	for i := 0; i < len(lines); i++ {
		if len(bytes.TrimSpace(lines[i])) == 0 {
			continue
		}

		a, err := parseBulkAction(lines[i], i+1, defaultIndex)
		if err != nil {
			return nil, err
		}

		if a.op != opDelete {
			i++
			if i >= len(lines) {
				return nil, illegal("Malformed action/metadata line [%d], a source line is missing after it", i)
			}

			a.source = lines[i]
		}

		out = append(out, *a)
		problems = a.validate(problems)
	}

	if len(problems) > 0 {
		return nil, badRequest(typeValidation, "Validation Failed: %s", strings.Join(problems, ""))
	}

	return out, nil
}

// validate appends the numbered problems of an action.
func (a *bulkAction) validate(problems []string) []string {
	add := func(msg string) {
		problems = append(problems, strconv.Itoa(len(problems)+1)+": "+msg+";")
	}

	if a.index == "" {
		add("index is missing")
	}

	if a.id == "" && (a.op == opDelete || a.op == opUpdate) {
		add("id is missing")
	}

	return problems
}

func parseBulkAction(line []byte, num int, defaultIndex string) (*bulkAction, error) {
	v, err := decode(line)
	obj, ok := v.(map[string]any)

	if err != nil || !ok || len(obj) != 1 {
		return nil, illegal("Malformed action/metadata line [%d], expected START_OBJECT with one action", num)
	}

	a := &bulkAction{index: defaultIndex}

	for op, raw := range obj {
		meta, isObj := raw.(map[string]any)
		if !isObj {
			return nil, illegal("Malformed action/metadata line [%d], expected START_OBJECT for the action [%s]", num, op)
		}

		switch op {
		case opIndex, opCreate, opUpdate, opDelete:
			a.op = op
		default:
			return nil, illegal("Malformed action/metadata line [%d], expected field [create], [delete], [index] or [update] but found [%s]",
				num, op)
		}

		a.opts.Create = op == opCreate

		for k, v := range meta {
			if err := a.meta(k, v, num); err != nil {
				return nil, err
			}
		}
	}

	return a, nil
}

func (a *bulkAction) meta(k string, v any, num int) error {
	s := scalarString(v)

	var err error

	switch k {
	case metaIndex:
		a.index = s
	case fieldID:
		if v != nil {
			a.id = s
		}
	case "_type":
		if s != docType {
			return Unsupported("the mapping type [%s]", s)
		}
	case "retry_on_conflict":
	case "if_seq_no":
		a.opts.IfSeqNo, err = ParseSeqNo(k, s)
	case "if_primary_term":
		a.opts.IfPrimaryTerm, err = ParseSeqNo(k, s)
	default:
		return Unsupported("the bulk parameter [%s] on line [%d]", k, num)
	}

	return err
}
