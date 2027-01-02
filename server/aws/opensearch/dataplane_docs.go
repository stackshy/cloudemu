package opensearch

import (
	"context"
	"net/url"

	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// Document actions.

// writeInput reads a write of one document.
func (c *call) writeInput() (*driver.WriteDocumentInput, error) {
	in := &driver.WriteDocumentInput{Index: c.index, ID: c.id, Body: c.body, Create: c.query.Get("op_type") == opCreate}

	for name, dst := range map[string]**int64{"if_seq_no": &in.IfSeqNo, "if_primary_term": &in.IfPrimaryTerm} {
		if !c.query.Has(name) {
			continue
		}

		n, err := driver.ParseSeqNo(name, c.query.Get(name))
		if err != nil {
			return in, err
		}

		*dst = n
	}

	return in, nil
}

// written is the reply to a document write.
func (c *call) written(res *driver.WriteResult, err error) (*reply, error) {
	if err != nil {
		return nil, err
	}

	rep := &reply{status: writeStatus(res), body: res}
	if res.Result == driver.ResultCreated {
		rep.location = c.base + "/" + url.PathEscape(res.Index) + "/_doc/" + url.PathEscape(res.ID)
	}

	return rep, nil
}

func putDocument(ctx context.Context, c *call) (*reply, error) {
	in, err := c.writeInput()
	if err != nil {
		return c.refuse(ctx, err)
	}

	return c.written(c.os.IndexDocument(ctx, c.domain, in))
}

func createDocument(ctx context.Context, c *call) (*reply, error) {
	in, err := c.writeInput()
	if err != nil {
		return c.refuse(ctx, err)
	}

	in.Create = true

	return c.written(c.os.IndexDocument(ctx, c.domain, in))
}

func updateDocument(ctx context.Context, c *call) (*reply, error) {
	in, err := c.writeInput()
	if err != nil {
		return c.refuse(ctx, err)
	}

	return c.written(c.os.UpdateDocument(ctx, c.domain, in))
}

func deleteDocument(ctx context.Context, c *call) (*reply, error) {
	in, err := c.writeInput()
	if err != nil {
		return c.refuse(ctx, err)
	}

	return c.written(c.os.DeleteDocument(ctx, c.domain, driver.DeleteDocumentInput{
		Index: in.Index, ID: in.ID, Create: in.Create, IfSeqNo: in.IfSeqNo, IfPrimaryTerm: in.IfPrimaryTerm,
	}))
}

func (c *call) getInput() *driver.GetDocumentInput {
	f, _ := c.sourceParams()

	return &driver.GetDocumentInput{Index: c.index, ID: c.id, Source: f}
}

func getDocument(ctx context.Context, c *call) (*reply, error) {
	res, err := c.os.GetDocument(ctx, c.domain, c.getInput())
	if err != nil {
		return nil, err
	}

	return &reply{status: foundStatus(res.Found), body: res}, nil
}

func getSource(ctx context.Context, c *call) (*reply, error) {
	return replyWith(c.os.GetDocumentSource(ctx, c.domain, c.getInput()))
}

// bulkResponse is the answer to a bulk request. Each item is keyed by its
// operation.
type bulkResponse struct {
	Took   int              `json:"took"`
	Errors bool             `json:"errors"`
	Items  []map[string]any `json:"items"`
}

// bulkWrite is a successful bulk item: a write result with its status.
type bulkWrite struct {
	*driver.WriteResult
	HTTPStatus int `json:"status"`
}

func bulk(ctx context.Context, c *call) (*reply, error) {
	items, err := c.os.BulkDocuments(ctx, c.domain, c.index, c.body)
	if err != nil {
		return nil, err
	}

	out := bulkResponse{Items: make([]map[string]any, 0, len(items))}

	for i := range items {
		it := &items[i]
		if it.Err != nil {
			out.Errors = true
			out.Items = append(out.Items, map[string]any{it.Op: bulkFailure(it)})
		} else {
			out.Items = append(out.Items, map[string]any{it.Op: bulkWrite{WriteResult: it.Result, HTTPStatus: writeStatus(it.Result)}})
		}
	}

	return ok(out)
}

// bulkFailure is a bulk item that failed.
func bulkFailure(it *driver.BulkItem) map[string]any {
	status, obj := itemError(it.Err)
	out := map[string]any{fieldIndex: it.Index, fieldID: it.ID, fieldStatus: status, fieldError: obj}

	if it.ID == "" {
		out[fieldID] = nil
	}

	if it.Type != "" {
		out["_type"] = it.Type
	}

	return out
}

func mget(ctx context.Context, c *call) (*reply, error) {
	f, _ := c.sourceParams()

	items, err := c.os.MultiGetDocuments(ctx, c.domain, &driver.MultiGetInput{Index: c.index, Body: c.body, Source: f})
	if err != nil {
		return nil, err
	}

	docs := make([]any, 0, len(items))

	for i := range items {
		it := &items[i]
		if it.Err != nil {
			docs = append(docs, map[string]any{fieldIndex: it.Index, fieldID: it.ID, fieldError: errorObject(it.Err)})
		} else {
			docs = append(docs, it.Result)
		}
	}

	return ok(map[string]any{"docs": docs})
}
