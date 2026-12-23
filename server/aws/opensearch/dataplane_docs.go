package opensearch

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/stackshy/cloudemu/v2/services/opensearch/searchengine"
)

// Document actions.

func (c *call) writeOptions() (searchengine.WriteOptions, error) {
	o := searchengine.WriteOptions{Create: c.query.Get("op_type") == opCreate}

	for name, dst := range map[string]**int64{"if_seq_no": &o.IfSeqNo, "if_primary_term": &o.IfPrimaryTerm} {
		if !c.query.Has(name) {
			continue
		}

		n, err := searchengine.ParseSeqNo(name, c.query.Get(name))
		if err != nil {
			return o, err
		}

		*dst = n
	}

	return o, nil
}

// written is the reply to a document write.
func written(res *searchengine.WriteResult, err error) (*reply, error) {
	if err != nil {
		return nil, err
	}

	rep := &reply{status: res.Status(), body: res}
	if rep.status == http.StatusCreated {
		rep.location = "/" + url.PathEscape(res.Index) + "/_doc/" + url.PathEscape(res.ID)
	}

	return rep, nil
}

func putDocument(c *call) (*reply, error) {
	o, err := c.writeOptions()
	if err != nil {
		return nil, err
	}

	return written(c.cluster.IndexDocument(c.index, c.id, c.body, o))
}

func createDocument(c *call) (*reply, error) {
	o, err := c.writeOptions()
	if err != nil {
		return nil, err
	}

	o.Create = true

	return written(c.cluster.IndexDocument(c.index, c.id, c.body, o))
}

func updateDocument(c *call) (*reply, error) {
	o, err := c.writeOptions()
	if err != nil {
		return nil, err
	}

	return written(c.cluster.UpdateDocument(c.index, c.id, c.body, o))
}

func deleteDocument(c *call) (*reply, error) {
	o, err := c.writeOptions()
	if err != nil {
		return nil, err
	}

	return written(c.cluster.DeleteDocument(c.index, c.id, o))
}

// fetch reads a document with a source filter applied.
func (c *call) fetch(index, id string, f searchengine.SourceFilter) (*searchengine.GetResult, error) {
	res, err := c.cluster.GetDocument(index, id)
	if err != nil || !res.Found {
		return res, err
	}

	res.Source, err = f.Apply(res.Source)

	return res, err
}

func getDocument(c *call) (*reply, error) {
	f, _ := c.sourceParams()

	res, err := c.fetch(c.index, c.id, f)
	if err != nil {
		return nil, err
	}

	rep := &reply{status: http.StatusOK, body: res}
	if !res.Found {
		rep.status = http.StatusNotFound
	}

	return rep, nil
}

func getSource(c *call) (*reply, error) {
	f, _ := c.sourceParams()

	res, err := c.fetch(c.index, c.id, f)
	if err != nil {
		return nil, err
	}

	if !res.Found || res.Source == nil {
		return nil, &searchengine.Error{
			Status: http.StatusNotFound, Type: "resource_not_found_exception",
			Reason: "Document not found [" + c.index + "]/[" + c.id + "]",
		}
	}

	return ok(res.Source)
}

func bulk(c *call) (*reply, error) {
	res, err := c.cluster.Bulk(c.index, c.body)
	if err != nil {
		return nil, err
	}

	return ok(res)
}

// mgetItem is one document of a multi-get.
type mgetItem struct {
	Index  string          `json:"_index"`
	ID     json.RawMessage `json:"_id"`
	Source json.RawMessage `json:"_source"`
}

func mgetError(reason string) error {
	return &searchengine.Error{Status: http.StatusBadRequest, Type: "action_request_validation_exception", Reason: reason}
}

func mget(c *call) (*reply, error) {
	items, err := c.mgetItems()
	if err != nil {
		return nil, err
	}

	filter, _ := c.sourceParams()
	docs := make([]any, 0, len(items))

	for i := range items {
		it := &items[i]
		id := scalarID(it.ID)

		if it.Index == "" || id == "" {
			return nil, mgetError("Validation Failed: 1: index and id are required;")
		}

		f := filter

		if len(it.Source) > 0 {
			if f, err = searchengine.ParseSourceFilter(it.Source); err != nil {
				return nil, err
			}
		}

		res, err := c.fetch(it.Index, id, f)

		var e *searchengine.Error

		switch {
		case errors.As(err, &e):
			docs = append(docs, map[string]any{"_index": it.Index, "_id": id, fieldError: e.Body()[fieldError]})
		case err != nil:
			return nil, err
		default:
			docs = append(docs, res)
		}
	}

	return ok(map[string]any{fieldDocs: docs})
}

// mgetItems reads {fieldDocs: [...]} or {"ids": [...]}.
func (c *call) mgetItems() ([]mgetItem, error) {
	var keys map[string]json.RawMessage

	var req struct {
		Docs []mgetItem        `json:"docs"`
		IDs  []json.RawMessage `json:"ids"`
	}

	if json.Unmarshal(c.body, &keys) != nil || json.Unmarshal(c.body, &req) != nil {
		return nil, &searchengine.Error{
			Status: http.StatusBadRequest, Type: "parsing_exception", Reason: "Failed to parse the multi get request body",
		}
	}

	for k := range keys {
		if k != fieldDocs && k != "ids" {
			return nil, searchengine.Unsupported("[%s] in a multi get request", k)
		}
	}

	for _, id := range req.IDs {
		req.Docs = append(req.Docs, mgetItem{ID: id})
	}

	if len(req.Docs) == 0 {
		return nil, mgetError("Validation Failed: 1: no documents to get;")
	}

	for i := range req.Docs {
		if req.Docs[i].Index == "" {
			req.Docs[i].Index = c.index
		}
	}

	return req.Docs, nil
}

// scalarID reads an ID given as a JSON string or number.
func scalarID(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}

	return string(raw)
}
