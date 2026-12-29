package tablestorage

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	"github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

// The functions here tell the authenticate stage what a request does, read the
// same way as the handler reads it. The body stays readable.

// ReadBatch returns the operations and the table of a batch request to account.
func ReadBatch(r *http.Request, account string) (ops []driver.BatchOp, table string, err error) {
	body, err := server.PeekBody(r, maxBatchBytes)
	if err != nil {
		return nil, "", err
	}

	c := r.Clone(r.Context())
	c.Body = io.NopCloser(bytes.NewReader(body))

	return parseBatch(nil, c, account)
}

// EntityKeys returns the keys of the entity a request to path, a path below
// the account, reads or writes. ok is false when it names none.
func EntityKeys(r *http.Request, path string) (partitionKey, rowKey string, ok bool) {
	if _, predicate, found := splitEntityPath(path); found {
		return parseKeyPredicate(predicate)
	}

	body, err := server.PeekBody(r, maxBatchBytes)
	if err != nil {
		return "", "", false
	}

	var ent map[string]any
	if json.Unmarshal(body, &ent) != nil {
		return "", "", false
	}

	return asString(ent["PartitionKey"]), asString(ent["RowKey"]), true
}

// IsQuery reports whether path addresses the entities of a table as a whole.
func IsQuery(path string) bool {
	_, predicate, ok := splitEntityPath(path)

	return ok && strings.TrimSpace(predicate) == ""
}

// openKeys returns the keys the SAS of r opens, everything without one or with
// authentication off.
func openKeys(r *http.Request) azurestorage.KeyRange {
	if _, ok := authctx.CallerFrom(r.Context()); !ok {
		return azurestorage.KeyRange{}
	}

	s, _ := azurestorage.RequestSAS(r)

	return s.KeyRange()
}
