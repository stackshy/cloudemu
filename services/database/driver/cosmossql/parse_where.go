package cosmossql

import cerrors "github.com/stackshy/cloudemu/v2/errors"

func (p *parser) parsePredicate() (Expr, error) { return p.parseOr() }

func (p *parser) parseOr() (Expr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}

	return p.parseOrTail(left)
}

func (p *parser) parseOrTail(left Expr) (Expr, error) {
	for p.accept(opOr) {
		right, rerr := p.parseAnd()
		if rerr != nil {
			return nil, rerr
		}

		left = &BinaryExpr{Op: opOr, Left: left, Right: right}
	}

	return left, nil
}

func (p *parser) parseAnd() (Expr, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}

	return p.parseAndTail(left)
}

func (p *parser) parseAndTail(left Expr) (Expr, error) {
	for p.accept(opAnd) {
		right, rerr := p.parseNot()
		if rerr != nil {
			return nil, rerr
		}

		left = &BinaryExpr{Op: opAnd, Left: left, Right: right}
	}

	return left, nil
}

func (p *parser) parseNot() (Expr, error) {
	if p.accept(opNot) {
		child, err := p.parseNot()
		if err != nil {
			return nil, err
		}

		return &UnaryExpr{Op: opNot, Operand: child}, nil
	}

	return p.parsePrimaryPred()
}

func (p *parser) parsePrimaryPred() (Expr, error) {
	if p.keyword("EXISTS") && p.peekAt(1).kind == tLParen {
		return p.parseExists()
	}

	if p.peek().kind == tLParen {
		inner, isPred, err := p.parseParenItem()
		if err != nil {
			return nil, err
		}

		if isPred {
			return inner, nil
		}

		lhs, err := p.finishScalarTail(inner)
		if err != nil {
			return nil, err
		}

		return p.parseComparisonTail(lhs)
	}

	lhs, err := p.parseAddExpr()
	if err != nil {
		return nil, err
	}

	return p.parseComparisonTail(lhs)
}

// parseParenItem parses '(' <expr-or-predicate> ')' in a single linear pass
// without backtracking. isPred reports whether the parenthesized group already
// closed a boolean predicate rather than a scalar value expression.
func (p *parser) parseParenItem() (res Expr, isPred bool, err error) {
	p.next() // '('

	if p.keyword(opNot) || (p.keyword("EXISTS") && p.peekAt(1).kind == tLParen) {
		return p.parseClosedPredicate()
	}

	inner, innerIsPred, ierr := p.parseParenInnerStart()
	if ierr != nil {
		return nil, false, ierr
	}

	if innerIsPred {
		return p.finishParenPredicate(inner)
	}

	return p.finishParenScalarOrPred(inner)
}

func (p *parser) parseClosedPredicate() (res Expr, isPred bool, err error) {
	pred, perr := p.parsePredicate()
	if perr != nil {
		return nil, false, perr
	}

	if cerr := p.expectKind(tRParen, "')'"); cerr != nil {
		return nil, false, cerr
	}

	return pred, true, nil
}

func (p *parser) finishParenScalarOrPred(inner Expr) (res Expr, isPred bool, err error) {
	lhs, herr := p.finishScalarTail(inner)
	if herr != nil {
		return nil, false, herr
	}

	if p.peek().kind == tRParen {
		p.next()
		return lhs, false, nil
	}

	pred, cerr := p.parseComparisonTail(lhs)
	if cerr != nil {
		return nil, false, cerr
	}

	return p.finishParenPredicate(pred)
}

func (p *parser) parseParenInnerStart() (res Expr, isPred bool, err error) {
	if p.peek().kind == tLParen {
		return p.parseParenItem()
	}

	atom, aerr := p.parseUnaryExpr()

	return atom, false, aerr
}

func (p *parser) finishScalarTail(inner Expr) (Expr, error) {
	mul, err := p.parseMulTail(inner)
	if err != nil {
		return nil, err
	}

	return p.parseAddTail(mul)
}

func (p *parser) finishParenPredicate(pred Expr) (res Expr, isPred bool, err error) {
	andExpr, err := p.parseAndTail(pred)
	if err != nil {
		return nil, false, err
	}

	orExpr, err := p.parseOrTail(andExpr)
	if err != nil {
		return nil, false, err
	}

	if err := p.expectKind(tRParen, "')'"); err != nil {
		return nil, false, err
	}

	return orExpr, true, nil
}

func (p *parser) hasNegatedRangeOp() bool {
	return p.keyword(opNot) && (p.keywordAt(1, "IN") || p.keywordAt(1, "BETWEEN") || p.keywordAt(1, "LIKE"))
}

func (p *parser) parseExists() (Expr, error) {
	p.next() // EXISTS
	p.next() // '('

	return p.finishExists()
}

func (p *parser) finishExists() (Expr, error) {
	sub, err := p.parseStatementMode(true)
	if err != nil {
		return nil, err
	}

	if err := p.expectKind(tRParen, "')'"); err != nil {
		return nil, err
	}

	return &ExistsExpr{Subquery: sub}, nil
}

func (p *parser) parseComparisonTail(left Expr) (Expr, error) {
	not := false

	if p.hasNegatedRangeOp() {
		p.next()

		not = true
	}

	if res, ok, rerr := p.parseRangeOrRelOp(left, not); ok || rerr != nil {
		return res, rerr
	}

	if !not {
		if fc, ok := left.(*FuncCallExpr); ok && isBoolFunc(fc.Name) {
			return fc, nil
		}
	}

	return nil, cerrors.Newf(cerrors.InvalidArgument, "expected an operator but found %q", p.peek().text)
}

func (p *parser) parseRangeOrRelOp(left Expr, not bool) (res Expr, matched bool, err error) {
	switch {
	case p.accept("IN"):
		res, err = p.parseIn(left, not)
		return res, true, err
	case p.accept("BETWEEN"):
		res, err = p.parseBetween(left, not)
		return res, true, err
	case p.accept("LIKE"):
		res, err = p.parseLike(left, not)
		return res, true, err
	case !not && p.peek().kind == tOp:
		op := normalizeOp(p.next().text)

		right, rerr := p.parseAddExpr()
		if rerr != nil {
			return nil, true, rerr
		}

		return &BinaryExpr{Op: op, Left: left, Right: right}, true, nil
	default:
		return nil, false, nil
	}
}

func normalizeOp(op string) string {
	if op == opBangEqual {
		return opNotEqual
	}

	return op
}

func (p *parser) parseIn(left Expr, not bool) (Expr, error) {
	if err := p.expectKind(tLParen, "'('"); err != nil {
		return nil, err
	}

	var list []Expr

	for {
		op, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}

		list = append(list, op)

		if p.peek().kind != tComma {
			break
		}

		p.next()
	}

	if err := p.expectKind(tRParen, "')'"); err != nil {
		return nil, err
	}

	return &InExpr{Expr: left, List: list, Not: not}, nil
}

func (p *parser) parseBetween(left Expr, not bool) (Expr, error) {
	lo, err := p.parseAddExpr()
	if err != nil {
		return nil, err
	}

	if !p.accept(opAnd) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "expected AND in BETWEEN but found %q", p.peek().text)
	}

	hi, herr := p.parseAddExpr()
	if herr != nil {
		return nil, herr
	}

	return &BetweenExpr{Expr: left, Lo: lo, Hi: hi, Not: not}, nil
}

func (p *parser) parseLike(left Expr, not bool) (Expr, error) {
	pat, err := p.parseAddExpr()
	if err != nil {
		return nil, err
	}

	var esc Expr

	if p.accept("ESCAPE") {
		esc, err = p.parseAddExpr()
		if err != nil {
			return nil, err
		}
	}

	return &LikeExpr{Expr: left, Pattern: pat, Escape: esc, Not: not}, nil
}
