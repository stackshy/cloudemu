package searchengine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

const docType = "_doc"

// CompactSource copies a document without its insignificant whitespace.
func CompactSource(source []byte) json.RawMessage {
	var buf bytes.Buffer
	if err := json.Compact(&buf, source); err != nil {
		return bytes.Clone(source)
	}

	return buf.Bytes()
}

const (
	// maxIDBytes is the longest document ID.
	maxIDBytes = 512
	idMissing  = "id is missing"
)

// ValidateDocumentID checks the length of a document ID.
func ValidateDocumentID(id string) error {
	if why := longID(id); why != "" {
		return badRequest(typeValidation, "Validation Failed: 1: %s;", why)
	}

	return nil
}

// longID says why an ID is too long, and is empty for one that is not.
func longID(id string) string {
	if len(id) <= maxIDBytes {
		return ""
	}

	return fmt.Sprintf("id [%s] is too long, must be no longer than %d bytes but was: %d", id, maxIDBytes, len(id))
}

// RequireDocumentID refuses a write that needs an ID and has none.
func RequireDocumentID(id string) error {
	if id == "" {
		return badRequest(typeValidation, "Validation Failed: 1: %s;", idMissing)
	}

	return nil
}

// ParseSource reads a document, which is a JSON object.
func ParseSource(source []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(source)) == 0 {
		return nil, badRequest(typeValidation, "Validation Failed: 1: source is missing;")
	}

	v, err := decodeDocument(source)

	src, ok := v.(map[string]any)
	if err != nil || !ok {
		why := "the document is not a JSON object"
		if err != nil {
			why = err.Error()
		}

		return nil, rejected(typeMapperParsing,
			driver.SearchFailure{Cause: &driver.SearchFailureCause{Type: "json_parse_exception", Reason: why}}, "failed to parse")
	}

	return src, nil
}

// errNotUTF8 reports a document that is not UTF-8 text.
var errNotUTF8 = errors.New("Invalid UTF-8 in the document") //nolint:staticcheck // shown to the client as is

// decodeDocument is Decode for what is stored: Decode replaces bytes that are
// not UTF-8, and a document must not change on the way in.
func decodeDocument(source []byte) (any, error) {
	if !utf8.Valid(source) {
		return nil, errNotUTF8
	}

	return Decode(source)
}

// UpdateRequest is the body of a partial update.
type UpdateRequest struct {
	doc, upsert map[string]any
	docAsUpsert bool
	keepNoop    bool
}

// ParseUpdate reads the body of a partial update.
func ParseUpdate(body []byte) (*UpdateRequest, error) {
	if !utf8.Valid(body) {
		return nil, parsing("Failed to parse the request body: %s", errNotUTF8)
	}

	req, err := DecodeObject(body)
	if err != nil {
		return nil, err
	}

	u := &UpdateRequest{}

	for k, v := range req {
		if err := u.set(k, v); err != nil {
			return nil, err
		}
	}

	if u.doc == nil {
		return nil, badRequest(typeValidation, "Validation Failed: 1: script or doc is missing;")
	}

	return u, nil
}

// set reads one member of the body.
func (u *UpdateRequest) set(k string, v any) (err error) {
	switch k {
	case keyDoc, "upsert":
		obj, isObj := v.(map[string]any)
		if !isObj {
			return parsing("[UpdateRequest] field [%s] must be an object", k)
		}

		if k == keyDoc {
			u.doc = obj
		} else {
			u.upsert = obj
		}
	case "doc_as_upsert":
		u.docAsUpsert, err = boolOption(v)
	case "detect_noop":
		var detect bool

		detect, err = boolOption(v)
		u.keepNoop = !detect
	default:
		return driver.Unsupported("[%s] in an update request", k)
	}

	return err
}

// CheckConditional refuses an upsert in an update that is conditional on the
// stored document.
func (u *UpdateRequest) CheckConditional() error {
	switch {
	case u.docAsUpsert:
		return badRequest(typeValidation, "Validation Failed: 1: compare and write operations can not be used with upsert;")
	case u.upsert != nil:
		return badRequest(typeValidation, "Validation Failed: 1: upsert requests don't support `if_seq_no` and `if_primary_term`;")
	default:
		return nil
	}
}

// Insert returns the document an update stores when there is none yet, or nil.
func (u *UpdateRequest) Insert() map[string]any {
	if u.docAsUpsert {
		return u.doc
	}

	return u.upsert
}

// Merge returns a stored document with the partial one merged in, and whether
// that leaves it as it is.
func (u *UpdateRequest) Merge(source json.RawMessage) (next map[string]any, noop bool, err error) {
	cur, err := DecodeObject(source)
	if err != nil {
		return nil, false, err
	}

	next = mergeDocs(CloneMap(cur), u.doc)

	return next, !u.keepNoop && reflect.DeepEqual(cur, next), nil
}

// mergeDocs merges a partial document: objects recursively, anything else by
// replacement.
func mergeDocs(dst, src map[string]any) map[string]any {
	for k, v := range src {
		sub, ok := v.(map[string]any)
		cur, isObj := dst[k].(map[string]any)

		if ok && isObj {
			dst[k] = mergeDocs(cur, sub)
		} else {
			dst[k] = v
		}
	}

	return dst
}

// Bulk operations.
const (
	OpIndex  = "index"
	OpCreate = "create"
	OpUpdate = "update"
	OpDelete = "delete"
)

// BulkAction is one action of a bulk request.
type BulkAction struct {
	Op string
	driver.WriteDocumentInput
}

// ParseBulk reads the whole body before anything runs, so a malformed line
// rejects the request.
func ParseBulk(defaultIndex string, body []byte) ([]BulkAction, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, badRequest("parse_exception", "request body is required")
	}

	if body[len(body)-1] != '\n' {
		return nil, illegal("The bulk request must be terminated by a newline [\\n]")
	}

	lines := bytes.Split(body[:len(body)-1], []byte("\n"))

	var (
		out      []BulkAction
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

		if a.Op != OpDelete {
			i++
			if i >= len(lines) {
				return nil, illegal("Malformed action/metadata line [%d], a source line is missing after it", i)
			}

			a.Body = lines[i]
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
func (a *BulkAction) validate(problems []string) []string {
	add := func(msg string) {
		problems = append(problems, strconv.Itoa(len(problems)+1)+": "+msg+";")
	}

	if a.Index == "" {
		add("index is missing")
	}

	if a.ID == "" && (a.Op == OpDelete || a.Op == OpUpdate) {
		add(idMissing)
	}

	if why := longID(a.ID); why != "" && a.Op != OpDelete {
		add(why)
	}

	return problems
}

func parseBulkAction(line []byte, num int, defaultIndex string) (*BulkAction, error) {
	v, err := Decode(line)
	obj, ok := v.(map[string]any)

	if err != nil || !ok || len(obj) != 1 {
		return nil, illegal("Malformed action/metadata line [%d], expected START_OBJECT with one action", num)
	}

	a := &BulkAction{WriteDocumentInput: driver.WriteDocumentInput{Index: defaultIndex}}

	for op, raw := range obj {
		meta, isObj := raw.(map[string]any)
		if !isObj {
			return nil, illegal("Malformed action/metadata line [%d], expected START_OBJECT for the action [%s]", num, op)
		}

		switch op {
		case OpIndex, OpCreate, OpUpdate, OpDelete:
			a.Op = op
		default:
			return nil, illegal("Malformed action/metadata line [%d], expected field [create], [delete], [index] or [update] but found [%s]",
				num, op)
		}

		a.Create = op == OpCreate

		for k, v := range meta {
			if err := a.meta(k, v, num); err != nil {
				return nil, err
			}
		}
	}

	return a, nil
}

func (a *BulkAction) meta(k string, v any, num int) error {
	s := scalarString(v)

	var err error

	switch k {
	case metaIndex:
		a.Index = s
	case fieldID:
		if v != nil {
			a.ID = s
		}
	case metaType:
		if s != docType {
			return driver.Unsupported("the mapping type [%s]", s)
		}
	case "retry_on_conflict":
	case "if_seq_no":
		a.IfSeqNo, err = driver.ParseSeqNo(k, s)
	case "if_primary_term":
		a.IfPrimaryTerm, err = driver.ParseSeqNo(k, s)
	default:
		return driver.Unsupported("the bulk parameter [%s] on line [%d]", k, num)
	}

	return err
}

const (
	keyDocs = "docs"
	keyIDs  = "ids"

	multiGetUnreadable = "Failed to parse the multi get request body"
)

// multiGetDoc is one document a multi-get asks for.
type multiGetDoc struct {
	Index  string
	ID     json.RawMessage
	Source json.RawMessage
}

// parseMultiGetDoc reads one item of "docs". A key that is not supported is
// refused, not left out without a word.
func parseMultiGetDoc(keys map[string]json.RawMessage, defaultIndex string) (multiGetDoc, error) {
	var d multiGetDoc

	for k, v := range keys {
		switch k {
		case metaIndex:
			if json.Unmarshal(v, &d.Index) != nil {
				return d, parsing(multiGetUnreadable)
			}
		case fieldID:
			d.ID = v
		case keySource:
			d.Source = v
		case metaType:
			if t, _ := scalarID(v); t != docType {
				return d, driver.Unsupported("the mapping type [%s]", t)
			}
		default:
			return d, driver.Unsupported("[%s] in a document of a multi get request", k)
		}
	}

	if d.Index == "" {
		d.Index = defaultIndex
	}

	return d, nil
}

// ParseMultiGet reads {"docs": [...]} or {"ids": [...]} into the documents it
// asks for. The filter of a document replaces the one of the request.
func ParseMultiGet(in *driver.MultiGetInput) ([]driver.GetDocumentInput, error) {
	docs, err := parseMultiGet(in.Index, in.Body)
	if err != nil {
		return nil, err
	}

	out := make([]driver.GetDocumentInput, 0, len(docs))

	for i := range docs {
		id, ok := scalarID(docs[i].ID)
		if !ok {
			return nil, parsing("%s: the ID of a document must be a string or a number", multiGetUnreadable)
		}

		d := driver.GetDocumentInput{Index: docs[i].Index, ID: id, Source: in.Source}

		if d.Index == "" || d.ID == "" {
			return nil, badRequest(typeValidation, "Validation Failed: 1: index and id are required;")
		}

		if len(docs[i].Source) > 0 {
			if d.Source, err = readSourceFilter(docs[i].Source); err != nil {
				return nil, err
			}
		}

		out = append(out, d)
	}

	return out, nil
}

// parseMultiGet decodes the body.
func parseMultiGet(defaultIndex string, body []byte) ([]multiGetDoc, error) {
	var keys map[string]json.RawMessage

	var req struct {
		Docs []map[string]json.RawMessage `json:"docs"`
		IDs  []json.RawMessage            `json:"ids"`
	}

	if json.Unmarshal(body, &keys) != nil || json.Unmarshal(body, &req) != nil {
		return nil, parsing(multiGetUnreadable)
	}

	for k := range keys {
		if k != keyDocs && k != keyIDs {
			return nil, driver.Unsupported("[%s] in a multi get request", k)
		}
	}

	docs := make([]multiGetDoc, 0, len(req.Docs)+len(req.IDs))

	for _, item := range req.Docs {
		d, err := parseMultiGetDoc(item, defaultIndex)
		if err != nil {
			return nil, err
		}

		docs = append(docs, d)
	}

	for _, id := range req.IDs {
		docs = append(docs, multiGetDoc{Index: defaultIndex, ID: id})
	}

	if len(docs) == 0 {
		return nil, badRequest(typeValidation, "Validation Failed: 1: no documents to get;")
	}

	return docs, nil
}

// scalarID reads an ID given as a JSON string or number. ok is false for an
// object or an array.
func scalarID(raw json.RawMessage) (id string, ok bool) {
	var s string
	if len(raw) == 0 || json.Unmarshal(raw, &s) == nil {
		return s, true
	}

	return string(raw), raw[0] != '{' && raw[0] != '['
}
