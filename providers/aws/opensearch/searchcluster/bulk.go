package searchcluster

import (
	"github.com/stackshy/cloudemu/v2/internal/searchengine"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// Bulk runs a newline-delimited bulk body. defaultIndex applies to the actions
// that name none. A failing action does not stop the others.
func (c *Cluster) Bulk(defaultIndex string, body []byte) ([]driver.BulkItem, error) {
	actions, err := searchengine.ParseBulk(defaultIndex, body)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	out := make([]driver.BulkItem, 0, len(actions))
	for i := range actions {
		out = append(out, c.bulkItem(&actions[i]))
	}

	return out, nil
}

func (c *Cluster) bulkItem(a *searchengine.BulkAction) driver.BulkItem {
	item := driver.BulkItem{Op: a.Op, Index: a.Index, Type: c.Version().DocType(), ID: a.ID}
	opts := WriteOptions{Create: a.Create, IfSeqNo: a.IfSeqNo, IfPrimaryTerm: a.IfPrimaryTerm}

	switch a.Op {
	case searchengine.OpDelete:
		item.Result, item.Err = c.deleteDocument(a.Index, a.ID, opts)
	case searchengine.OpUpdate:
		item.Result, item.Err = c.updateDocument(a.Index, a.ID, a.Body, opts)
	default:
		item.Result, item.Err = c.indexDocument(a.Index, a.ID, a.Body, opts)
	}

	return item
}
