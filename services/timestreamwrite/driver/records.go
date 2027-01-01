package driver

// Dimension is a record dimension. DimensionValueType is always VARCHAR.
type Dimension struct {
	Name               string
	Value              string
	DimensionValueType string
}

// MeasureValue is one named, typed value of a MULTI measure record.
type MeasureValue struct {
	Name  string
	Type  string
	Value string
}

// Record is a time-series data point as sent to WriteRecords. Empty strings and
// nil pointers mean the member was omitted.
type Record struct {
	Dimensions       []Dimension
	MeasureName      string
	MeasureValue     string
	MeasureValueType string
	MeasureValues    []MeasureValue
	Time             string
	TimeUnit         string
	Version          *int64
}

// WriteRecordsInput is the input to WriteRecords.
type WriteRecordsInput struct {
	DatabaseName     string
	TableName        string
	CommonAttributes *Record
	Records          []Record
}

// RecordsIngested counts the records a WriteRecords call accepted, split by the
// store that took them.
type RecordsIngested struct {
	MemoryStore   int32
	MagneticStore int32
	Total         int32
}

// Measure value types.
const (
	MeasureDouble    = "DOUBLE"
	MeasureBigint    = "BIGINT"
	MeasureVarchar   = "VARCHAR"
	MeasureBoolean   = "BOOLEAN"
	MeasureTimestamp = "TIMESTAMP"
	MeasureMulti     = "MULTI"
)

// Time units.
const (
	TimeUnitMilliseconds = "MILLISECONDS"
	TimeUnitSeconds      = "SECONDS"
	TimeUnitMicroseconds = "MICROSECONDS"
	TimeUnitNanoseconds  = "NANOSECONDS"
)
