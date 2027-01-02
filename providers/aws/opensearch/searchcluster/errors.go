package searchcluster

import (
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

func indexNotFound(name string) error {
	return driver.NewSearchError(cerrors.NotFound, "index_not_found_exception", "no such index ["+name+"]", driver.SearchFailure{
		Meta: map[string]any{"index": name, "index_uuid": uuidUnknown, "resource.id": name, "resource.type": "index_or_alias"},
	})
}

// docMeta names the shard of a document in an error object.
func (x *index) docMeta() map[string]any {
	meta := x.Meta()
	meta["shard"] = "0"

	return meta
}

func (x *index) conflict(format string, args ...any) error {
	return driver.NewSearchError(cerrors.Aborted, "version_conflict_engine_exception", fmt.Sprintf(format, args...),
		driver.SearchFailure{Meta: x.docMeta()})
}

func (x *index) documentMissing(id string) error {
	return driver.NewSearchError(cerrors.NotFound, "document_missing_exception", "["+id+"]: document missing",
		driver.SearchFailure{Meta: x.docMeta()})
}
