package metricmath

// Function names and argument keywords of the metric math language.
const (
	fnSum     = "SUM"
	fnAvg     = "AVG"
	fnMin     = "MIN"
	fnMax     = "MAX"
	fnMetrics = "METRICS"
	fnSearch  = "SEARCH"

	kwAsc    = "ASC"
	kwDesc   = "DESC"
	kwRepeat = "REPEAT"
	kwLinear = "LINEAR"
)

// Operators as written in an expression.
const (
	opLE  = "<="
	opGE  = ">="
	opEQ  = "=="
	opNE  = "!="
	opAnd = "&&"
	opOr  = "||"
)

// Argument counts of the functions that take an optional last argument.
const (
	sortArgsWithLimit = 4
	sortOrderArg      = 2
	sliceArgsWithEnd  = 3
	searchArgsWithPer = 3
	searchMaxStrArgs  = 2
)
