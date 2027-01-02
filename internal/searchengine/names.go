package searchengine

// Names that appear in more than one place of the API.
const (
	allIndexes  = "_all"
	uuidUnknown = "_na_"

	keyVersion = "version"
	keyShard   = "shard"
	keyDoc     = "doc"
	keyStatus  = "status"
	keyType    = "type"
	metaIndex  = "_index"
	metaType   = "_type"
	keySource  = "_source"
	keyOrder   = "order"
	modeMax    = "max"

	dynamicFalse = "false"

	kindByte        = "byte"
	kindShort       = "short"
	kindInteger     = "integer"
	kindDouble      = "double"
	kindScaledFloat = "scaled_float"

	// These name both a field type and a query or parameter.
	nameGeoShape    = "geo_shape"
	nameXYShape     = "xy_shape"
	nameRankFeature = "rank_feature"
	nameWildcard    = "wildcard"
	nameScript      = "script"
	nameDerived     = "derived"

	queryMatch       = "match"
	queryMatchPhrase = "match_phrase"
	queryMatchAll    = "match_all"
	queryMatchNone   = "match_none"
	queryKNN         = "knn"
	queryPrefix      = "prefix"

	paramIgnoreAbove     = "ignore_above"
	paramIgnoreMalformed = "ignore_malformed"
	paramNullValue       = "null_value"
	paramCopyTo          = "copy_to"
	paramEnrichment      = "semantic_enrichment"
	paramSearchAnalyzer  = "search_analyzer"
	paramCoerce          = "coerce"
	paramGlobalOrdinals  = "eager_global_ordinals"
	paramFielddata       = "fielddata"
	paramDocValues       = "doc_values"
	paramQuoteAnalyzer   = "search_quote_analyzer"
	paramMeta            = "meta"
	paramStore           = "store"
	paramNorms           = "norms"
	paramScalingFactor   = "scaling_factor"

	formatOptionalTime = "date_optional_time"
	layoutISOSeconds   = "2006-01-02T15:04:05"
)
