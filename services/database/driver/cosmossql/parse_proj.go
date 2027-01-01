package cosmossql

import (
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	fnIsDefined     = "IS_DEFINED"
	fnIsNull        = "IS_NULL"
	fnStartsWith    = "STARTSWITH"
	fnContains      = "CONTAINS"
	fnArrayContains = "ARRAY_CONTAINS"
	fnArrayLength   = "ARRAY_LENGTH"
	fnConcat        = "CONCAT"

	pairArgs   = 2
	tripleArgs = 3
)

func (p *parser) parseProjection() (Projection, error) {
	if p.peek().kind == tStar {
		p.next()
		return Projection{Kind: ProjStar}, nil
	}

	if p.accept("VALUE") {
		e, err := p.parseValueExpr()
		if err != nil {
			return Projection{}, err
		}

		return Projection{Kind: ProjValue, ValueExpr: e, ValuePath: simplePath(e)}, nil
	}

	fields, err := p.parseFieldList()
	if err != nil {
		return Projection{}, err
	}

	return Projection{Kind: ProjFields, Fields: fields}, nil
}

func (p *parser) parseFieldList() ([]ProjField, error) {
	var fields []ProjField

	for {
		e, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}

		field := ProjField{Expr: e, Path: simplePath(e)}

		if p.accept("AS") {
			if p.peek().kind != tIdent {
				return nil, cerrors.Newf(cerrors.InvalidArgument, "expected an alias but found %q", p.peek().text)
			}

			field.Alias = p.next().text
		}

		fields = append(fields, field)

		if p.peek().kind != tComma {
			return fields, nil
		}

		p.next()
	}
}

func (p *parser) parseValueExpr() (Expr, error) {
	return p.parseAddExpr()
}

func (p *parser) parseAddExpr() (Expr, error) {
	left, err := p.parseMulExpr()
	if err != nil {
		return nil, err
	}

	return p.parseAddTail(left)
}

func (p *parser) parseAddTail(left Expr) (Expr, error) {
	for p.peek().kind == tPlus || p.peek().kind == tMinus {
		op := p.next().text

		right, rerr := p.parseMulExpr()
		if rerr != nil {
			return nil, rerr
		}

		left = &BinaryExpr{Op: op, Left: left, Right: right}
	}

	return left, nil
}

func (p *parser) parseMulExpr() (Expr, error) {
	left, err := p.parseUnaryExpr()
	if err != nil {
		return nil, err
	}

	return p.parseMulTail(left)
}

func (p *parser) parseMulTail(left Expr) (Expr, error) {
	for p.peek().kind == tStar || p.peek().kind == tSlash || p.peek().kind == tPercent {
		op := p.next().text

		right, rerr := p.parseUnaryExpr()
		if rerr != nil {
			return nil, rerr
		}

		left = &BinaryExpr{Op: op, Left: left, Right: right}
	}

	return left, nil
}

func (p *parser) parseUnaryExpr() (Expr, error) {
	if p.peek().kind == tMinus || p.peek().kind == tPlus {
		op := p.next().text

		operand, err := p.parseUnaryExpr()
		if err != nil {
			return nil, err
		}

		return &UnaryExpr{Op: op, Operand: operand}, nil
	}

	return p.parseAtomExpr()
}

func (p *parser) parseAtomExpr() (Expr, error) {
	t := p.peek()

	//nolint:exhaustive // default reports an unexpected token.
	switch t.kind {
	case tLParen:
		return p.parseParenValue()
	case tLBracket:
		return p.parseArrayLiteral()
	case tLBrace:
		return p.parseObjectLiteral()
	case tParam:
		return p.parseParamExpr()
	case tString:
		p.next()
		return &LiteralExpr{Value: t.text}, nil
	case tNumber:
		return p.parseNumberExpr()
	case tIdent:
		return p.parseIdentExpr()
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument, "expected an operand but found %q", t.text)
	}
}

func (p *parser) parseParenValue() (Expr, error) {
	p.next() // '('

	e, err := p.parseValueExpr()
	if err != nil {
		return nil, err
	}

	if err := p.expectKind(tRParen, "')'"); err != nil {
		return nil, err
	}

	return e, nil
}

func (p *parser) parseArrayLiteral() (Expr, error) {
	p.next() // '['

	var items []Expr

	if p.peek().kind == tRBracket {
		p.next()
		return &ArrayLiteralExpr{Items: items}, nil
	}

	for {
		e, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}

		items = append(items, e)

		if p.peek().kind != tComma {
			break
		}

		p.next()
	}

	if err := p.expectKind(tRBracket, "']'"); err != nil {
		return nil, err
	}

	return &ArrayLiteralExpr{Items: items}, nil
}

func (p *parser) parseObjectLiteral() (Expr, error) {
	p.next() // '{'

	var fields []ObjectField

	if p.peek().kind == tRBrace {
		p.next()
		return &ObjectLiteralExpr{Fields: fields}, nil
	}

	for {
		kt := p.peek()
		if kt.kind != tString && kt.kind != tIdent {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "expected object key but found %q", kt.text)
		}

		p.next()

		if err := p.expectKind(tColon, "':'"); err != nil {
			return nil, err
		}

		val, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}

		fields = append(fields, ObjectField{Key: kt.text, Value: val})

		if p.peek().kind != tComma {
			break
		}

		p.next()
	}

	if err := p.expectKind(tRBrace, "'}'"); err != nil {
		return nil, err
	}

	return &ObjectLiteralExpr{Fields: fields}, nil
}

func (p *parser) parseParamExpr() (Expr, error) {
	t := p.next()

	v, ok := p.params[t.text]
	if !ok {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "no value supplied for parameter %q", t.text)
	}

	return &LiteralExpr{Value: v}, nil
}

func (p *parser) parseNumberExpr() (Expr, error) {
	t := p.next()

	f, err := strconv.ParseFloat(t.text, 64)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid number literal %q", t.text)
	}

	return &LiteralExpr{Value: f}, nil
}

func (p *parser) parseIdentExpr() (Expr, error) {
	upper := strings.ToUpper(p.peek().text)

	switch upper {
	case "TRUE":
		p.next()
		return &LiteralExpr{Value: true}, nil
	case "FALSE":
		p.next()
		return &LiteralExpr{Value: false}, nil
	case "NULL":
		p.next()
		return &LiteralExpr{Value: nil}, nil
	}

	if p.peekAt(1).kind == tLParen {
		return p.parseCallExpr(upper)
	}

	parts, err := p.parsePathParts()
	if err != nil {
		return nil, err
	}

	path := &PathExpr{Parts: parts}
	p.paths = append(p.paths, pathUse{scope: p.scope, path: path})

	return path, nil
}

func (p *parser) parseCallExpr(upper string) (Expr, error) {
	p.next() // name
	p.next() // '('

	if upper == "EXISTS" {
		return p.finishExists()
	}

	if isAggregate(upper) {
		return p.finishAggregate(upper)
	}

	return p.finishFuncCall(upper)
}

func (p *parser) finishAggregate(fn string) (Expr, error) {
	agg := &AggregateExpr{Func: fn}

	if fn == aggCount && (p.peek().kind == tStar || (p.peek().kind == tNumber && p.peekAt(1).kind == tRParen)) {
		p.next()

		agg.Star = true
	} else {
		arg, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}

		agg.Arg = arg
	}

	if err := p.expectKind(tRParen, "')'"); err != nil {
		return nil, err
	}

	return agg, nil
}

func (p *parser) finishFuncCall(fn string) (Expr, error) {
	var args []Expr

	if p.peek().kind != tRParen {
		for {
			arg, err := p.parseValueExpr()
			if err != nil {
				return nil, err
			}

			args = append(args, arg)

			if p.peek().kind != tComma {
				break
			}

			p.next()
		}
	}

	if err := p.expectKind(tRParen, "')'"); err != nil {
		return nil, err
	}

	if err := checkFuncArity(fn, len(args)); err != nil {
		return nil, err
	}

	return &FuncCallExpr{Name: fn, Args: args}, nil
}

func checkFuncArity(fn string, n int) error {
	switch fn {
	case fnIsDefined, fnIsNull, fnArrayLength:
		if n != 1 {
			return cerrors.Newf(cerrors.InvalidArgument, "%s expects 1 argument, got %d", fn, n)
		}
	case fnStartsWith, fnContains:
		if n != pairArgs {
			return cerrors.Newf(cerrors.InvalidArgument, "%s expects 2 arguments, got %d", fn, n)
		}
	case fnArrayContains:
		if n != pairArgs && n != tripleArgs {
			return cerrors.Newf(cerrors.InvalidArgument, "%s expects 2 or 3 arguments, got %d", fn, n)
		}
	case fnConcat:
		if n < pairArgs {
			return cerrors.Newf(cerrors.InvalidArgument, "%s expects at least 2 arguments, got %d", fn, n)
		}
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported function %q", fn)
	}

	return nil
}

func (p *parser) parsePathParts() ([]PathStep, error) {
	if p.peek().kind != tIdent {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "expected a property path but found %q", p.peek().text)
	}

	parts := []PathStep{{Name: p.next().text}}

	for {
		//nolint:exhaustive // only '.' and '[' continue a path.
		switch p.peek().kind {
		case tDot:
			p.next()

			if p.peek().kind != tIdent {
				return nil, cerrors.Newf(cerrors.InvalidArgument, "expected a property name but found %q", p.peek().text)
			}

			parts = append(parts, PathStep{Name: p.next().text})
		case tLBracket:
			part, err := p.parseBracket()
			if err != nil {
				return nil, err
			}

			parts = append(parts, part)
		default:
			return parts, nil
		}
	}
}

func (p *parser) parseBracket() (PathStep, error) {
	p.next() // '['

	t := p.peek()

	var part PathStep

	//nolint:exhaustive // default reports an unexpected token.
	switch t.kind {
	case tString:
		p.next()

		part = PathStep{Name: t.text}
	case tNumber:
		p.next()

		idx, err := strconv.Atoi(t.text)
		if err != nil {
			return part, cerrors.Newf(cerrors.InvalidArgument, "invalid array index %q", t.text)
		}

		part = PathStep{Index: idx, IsIndex: true}
	default:
		return part, cerrors.Newf(cerrors.InvalidArgument, "expected a property or index but found %q", t.text)
	}

	if err := p.expectKind(tRBracket, "']'"); err != nil {
		return part, err
	}

	return part, nil
}

func (p *parser) stripProjection(proj *Projection) {
	switch proj.Kind {
	case ProjFields:
		for i := range proj.Fields {
			if proj.Fields[i].Path != nil {
				proj.Fields[i].Path = p.strip(proj.Fields[i].Path)
			}
		}
	case ProjValue:
		if proj.ValuePath != nil {
			proj.ValuePath = p.strip(proj.ValuePath)
		}
	case ProjAggregate:
		if proj.Aggregate.Path != nil {
			proj.Aggregate.Path = p.strip(proj.Aggregate.Path)
		}
	case ProjStar:
	}
}

//nolint:gochecknoglobals // immutable keyword sets.
var (
	aggregateFuncs = map[string]bool{aggCount: true, aggSum: true, aggAvg: true, aggMin: true, aggMax: true}
	boolFuncs      = map[string]bool{
		fnStartsWith: true, fnContains: true, fnIsDefined: true, fnIsNull: true, fnArrayContains: true,
	}
)

func isAggregate(name string) bool { return aggregateFuncs[strings.ToUpper(name)] }
func isBoolFunc(name string) bool  { return boolFuncs[strings.ToUpper(name)] }
