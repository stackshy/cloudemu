package searchengine

import (
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// OpenSearch error types the engine returns, besides those of the driver.
const (
	typeIllegalArgument  = driver.TypeIllegalArgument
	typeParsing          = "parsing_exception"
	typeMapperParsing    = "mapper_parsing_exception"
	typeQueryShard       = "query_shard_exception"
	typeValidation       = "action_request_validation_exception"
	typeInvalidIndexName = "invalid_index_name_exception"
	typeStrictMapping    = "strict_dynamic_mapping_exception"
)

// Extra keys of an error object.
const (
	keyIndex     = "index"
	keyIndexUUID = "index_uuid"
)

func badRequest(typ, format string, args ...any) *cerrors.Error {
	return rejected(typ, driver.SearchFailure{}, format, args...)
}

// rejected is a badRequest that carries more than a reason.
func rejected(typ string, f driver.SearchFailure, format string, args ...any) *cerrors.Error {
	return driver.NewSearchError(cerrors.InvalidArgument, typ, fmt.Sprintf(format, args...), f)
}

func illegal(format string, args ...any) *cerrors.Error {
	return badRequest(typeIllegalArgument, format, args...)
}

func parsing(format string, args ...any) *cerrors.Error {
	return badRequest(typeParsing, format, args...)
}

func mapperParsing(format string, args ...any) *cerrors.Error {
	return badRequest(typeMapperParsing, format, args...)
}

// Meta names an index in an error object.
func (x *Index) Meta() map[string]any {
	return map[string]any{keyIndex: x.Name, keyIndexUUID: x.UUID}
}

// shardError is an error a query hits on one index's shards.
func (x *Index) shardError(format string, args ...any) *cerrors.Error {
	return x.shardFailure(typeQueryShard, format, args...)
}

// shardFailure is a shardError of another type.
func (x *Index) shardFailure(typ, format string, args ...any) *cerrors.Error {
	return rejected(typ, driver.SearchFailure{Meta: x.Meta(), Shard: true, ShardIndex: x.Name}, format, args...)
}
