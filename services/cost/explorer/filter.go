package explorer

import "github.com/stackshy/cloudemu/v2/services/cost"

// compileFilter hands a Filter to services/cost, which validates it and
// compiles it into a predicate over the priced lines.
func (x *Explorer) compileFilter(e *Expression) (cost.LinePredicate, error) {
	return cost.CompileFilter(toCostExpression(e), cost.FilterScope{AccountID: x.accountID, ServiceName: displayName})
}

// toCostExpression converts the explorer Expression into a cost.Expression.
func toCostExpression(e *Expression) *cost.Expression {
	if e == nil {
		return nil
	}

	return &cost.Expression{
		And:               toCostExpressions(e.And),
		Or:                toCostExpressions(e.Or),
		Not:               toCostExpression(e.Not),
		Dimensions:        (*cost.FilterValues)(e.Dimensions),
		Tags:              (*cost.FilterValues)(e.Tags),
		CostCategories:    e.CostCategories != nil,
		ProductAttributes: e.ProductAttributes != nil,
	}
}

// toCostExpressions keeps nil (member absent) apart from empty (an empty list).
func toCostExpressions(in []Expression) []cost.Expression {
	if in == nil {
		return nil
	}

	out := make([]cost.Expression, len(in))
	for i := range in {
		out[i] = *toCostExpression(&in[i])
	}

	return out
}
