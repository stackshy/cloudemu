package cosmossql

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSelectStar(t *testing.T) {
	s, err := Parse("SELECT * FROM c", nil)
	require.NoError(t, err)
	assert.Equal(t, ProjStar, s.Proj.Kind)
	assert.Nil(t, s.WhereExpr)
	assert.Equal(t, -1, s.Limit)
}

func TestParseWhereEval(t *testing.T) {
	s, err := Parse("SELECT * FROM c WHERE c.age >= @min AND c.status = 'active'",
		map[string]any{"@min": float64(18)})
	require.NoError(t, err)
	require.NotNil(t, s.WhereExpr)

	match, err := s.EvalWhere(map[string]any{"age": float64(20), "status": "active"})
	require.NoError(t, err)
	assert.True(t, match)

	match, _ = s.EvalWhere(map[string]any{"age": float64(10), "status": "active"})
	assert.False(t, match, "age below @min")

	match, _ = s.EvalWhere(map[string]any{"age": float64(20), "status": "archived"})
	assert.False(t, match, "wrong status")
}

func TestParseInBetweenOrNot(t *testing.T) {
	s, err := Parse("SELECT * FROM c WHERE c.n BETWEEN 1 AND 10 AND c.t IN ('a','b') AND NOT c.hidden = true", nil)
	require.NoError(t, err)

	match, _ := s.EvalWhere(map[string]any{"n": float64(5), "t": "a", "hidden": false})
	assert.True(t, match)

	match, _ = s.EvalWhere(map[string]any{"n": float64(50), "t": "a", "hidden": false})
	assert.False(t, match, "n out of BETWEEN range")

	match, _ = s.EvalWhere(map[string]any{"n": float64(5), "t": "z", "hidden": false})
	assert.False(t, match, "t not IN list")

	match, _ = s.EvalWhere(map[string]any{"n": float64(5), "t": "a", "hidden": true})
	assert.False(t, match, "NOT hidden=true")
}

func TestParseFunctions(t *testing.T) {
	item := map[string]any{
		"name": "hello",
		"tags": []any{"x", "y"},
		"opt":  nil,
	}

	cases := map[string]bool{
		"SELECT * FROM c WHERE STARTSWITH(c.name, 'he')":    true,
		"SELECT * FROM c WHERE STARTSWITH(c.name, 'zz')":    false,
		"SELECT * FROM c WHERE CONTAINS(c.name, 'ell')":     true,
		"SELECT * FROM c WHERE ARRAY_CONTAINS(c.tags, 'x')": true,
		"SELECT * FROM c WHERE ARRAY_CONTAINS(c.name, 'e')": false, // scalar, not array
		"SELECT * FROM c WHERE IS_DEFINED(c.name)":          true,
		"SELECT * FROM c WHERE IS_DEFINED(c.missing)":       false,
		"SELECT * FROM c WHERE IS_NULL(c.opt)":              true,
		"SELECT * FROM c WHERE NOT IS_DEFINED(c.missing)":   true,
	}

	for q, want := range cases {
		s, err := Parse(q, nil)
		require.NoError(t, err, q)

		got, err := s.EvalWhere(item)
		require.NoError(t, err, q)
		assert.Equal(t, want, got, q)
	}
}

func TestParseOrderByPaging(t *testing.T) {
	s, err := Parse("SELECT * FROM c WHERE c.a = 1 ORDER BY c.age DESC OFFSET 2 LIMIT 5", nil)
	require.NoError(t, err)

	require.Len(t, s.OrderBy, 1)
	assert.Equal(t, []string{"age"}, s.OrderBy[0].Path)
	assert.True(t, s.OrderBy[0].Desc)
	assert.Equal(t, 2, s.Offset)
	assert.Equal(t, 5, s.Limit)
}

func TestParseProjectionFields(t *testing.T) {
	s, err := Parse("SELECT c.a, c.b AS x FROM c", nil)
	require.NoError(t, err)
	require.Equal(t, ProjFields, s.Proj.Kind)
	require.Len(t, s.Proj.Fields, 2)
	assert.Equal(t, []string{"a"}, s.Proj.Fields[0].Path)
	assert.Equal(t, "x", s.Proj.Fields[1].Alias)
}

func TestParseValueAndAggregate(t *testing.T) {
	s, err := Parse("SELECT VALUE c.name FROM c", nil)
	require.NoError(t, err)
	assert.Equal(t, ProjValue, s.Proj.Kind)
	assert.Equal(t, []string{"name"}, s.Proj.ValuePath)

	s, err = Parse("SELECT VALUE COUNT(1) FROM c", nil)
	require.NoError(t, err)
	require.Equal(t, ProjAggregate, s.Proj.Kind)
	assert.Equal(t, "COUNT", s.Proj.Aggregate.Func)
	assert.False(t, s.Proj.Bare)

	s, err = Parse("SELECT DISTINCT TOP 3 c.city FROM c", nil)
	require.NoError(t, err)
	assert.True(t, s.Distinct)
	assert.Equal(t, 3, s.Top)
}

func TestParseErrors(t *testing.T) {
	for _, q := range []string{
		"", "SELECT c.a", "SELECT * FROM", "SELECT * FROM c WHERE",
		"SELECT * FROM c WHERE c.a", "SELECT * FROM c ORDER c.a",
		"SELECT * FROM c OFFSET 2", "SELECT * FROM c WHERE c.a = @p",
	} {
		_, err := Parse(q, nil)
		assert.Error(t, err, "%q should fail to parse", q)
	}
}

func TestParseGuardedNot(t *testing.T) {
	// NOT over a single-field predicate excludes documents missing that field
	// (Cosmos three-valued logic; the two-valued evaluator is guarded).
	cases := []string{
		"SELECT * FROM c WHERE NOT (c.status = 'deleted')",
		"SELECT * FROM c WHERE NOT STARTSWITH(c.name, 'x')",
		"SELECT * FROM c WHERE NOT ARRAY_CONTAINS(c.tags, 'x')",
		"SELECT * FROM c WHERE NOT c.n IN (1, 2)",
	}

	present := map[string]any{"status": "active", "name": "apple", "tags": []any{"a"}, "n": float64(9)}

	for _, q := range cases {
		s, err := Parse(q, nil)
		require.NoError(t, err, q)

		got, err := s.EvalWhere(present)
		require.NoError(t, err, q)
		assert.True(t, got, "present field should match: %s", q)

		got, err = s.EvalWhere(map[string]any{})
		require.NoError(t, err, q)
		assert.False(t, got, "absent field must be excluded: %s", q)
	}

	// NOT IS_DEFINED is intentionally NOT guarded: it matches absent fields.
	s, err := Parse("SELECT * FROM c WHERE NOT IS_DEFINED(c.x)", nil)
	require.NoError(t, err)

	got, _ := s.EvalWhere(map[string]any{})
	assert.True(t, got, "NOT IS_DEFINED matches an absent field")

	got, _ = s.EvalWhere(map[string]any{"x": float64(1)})
	assert.False(t, got, "NOT IS_DEFINED excludes a present field")
}

func TestEvalIssue2508Queries(t *testing.T) {
	items := []map[string]any{
		{"id": "1", "pk": "a", "name": "Bob", "n": float64(5), "tags": []any{"x"}},
	}

	cases := []struct {
		query string
		want  []any
	}{
		{"SELECT c.pk, COUNT(1) AS cnt FROM c GROUP BY c.pk", []any{map[string]any{"pk": "a", "cnt": float64(1)}}},
		{"SELECT VALUE t FROM c JOIN t IN c.tags", []any{"x"}},
		{"SELECT c.id FROM c WHERE EXISTS(SELECT VALUE t FROM t IN c.tags WHERE t='x')", []any{map[string]any{"id": "1"}}},
		{"SELECT c.n * 2 AS d FROM c", []any{map[string]any{"d": float64(10)}}},
		{"SELECT VALUE {'a':c.id} FROM c", []any{map[string]any{"a": "1"}}},
		{"SELECT c.id FROM c WHERE c.name LIKE 'B%'", []any{map[string]any{"id": "1"}}},
		{"SELECT COUNT(1) AS a, SUM(c.n) AS b FROM c", []any{map[string]any{"a": float64(1), "b": float64(5)}}},
		{"SELECT VALUE ARRAY_LENGTH(c.tags) FROM c", []any{float64(1)}},
		{"SELECT VALUE CONCAT(c.name,'!') FROM c", []any{"Bob!"}},
		{"SELECT c.id FROM c WHERE ARRAY_CONTAINS([5,7], c.n)", []any{map[string]any{"id": "1"}}},
	}

	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			stmt, err := Parse(tc.query, nil)
			require.NoError(t, err)

			got, err := stmt.Eval(items)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestEvalGroupByAndAggregates(t *testing.T) {
	items := []map[string]any{
		{"id": "1", "pk": "a", "sub": "x", "n": float64(2)},
		{"id": "2", "pk": "a", "sub": "x", "n": float64(8)},
		{"id": "3", "pk": "b", "sub": "y", "n": float64(5)},
		{"id": "4", "pk": "b", "sub": "y"},
	}

	stmt, err := Parse(
		"SELECT c.pk, COUNT(1) AS cnt, COUNT(c.n) AS definedN, SUM(c.n) AS s, AVG(c.n) AS av, MIN(c.n) AS lo, MAX(c.n) AS hi "+
			"FROM c GROUP BY c.pk", nil)
	require.NoError(t, err)
	assert.False(t, stmt.PagesByDocument())

	got, err := stmt.Eval(items)
	require.NoError(t, err)
	assert.ElementsMatch(t, []any{
		map[string]any{"pk": "b", "cnt": float64(2), "definedN": float64(1), "s": float64(5), "av": float64(5), "lo": float64(5), "hi": float64(5)},
		map[string]any{"pk": "a", "cnt": float64(2), "definedN": float64(2), "s": float64(10), "av": float64(5), "lo": float64(2), "hi": float64(8)},
	}, got)

	// Empty set: GROUP BY returns no rows; COUNT+SUM returns COUNT=0 without SUM; SUM alone returns no rows.
	emptyRes, err := stmt.Eval(nil)
	require.NoError(t, err)
	assert.Empty(t, emptyRes)

	s2, err := Parse("SELECT COUNT(1) AS a, SUM(c.n) AS b FROM c", nil)
	require.NoError(t, err)
	got2, err := s2.Eval(nil)
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"a": float64(0)}}, got2)

	s3, err := Parse("SELECT SUM(c.n) AS b FROM c", nil)
	require.NoError(t, err)
	got3, err := s3.Eval(nil)
	require.NoError(t, err)
	assert.Empty(t, got3)

	// Unnamed multiple aggregates assign $1, $2.
	s4, err := Parse("SELECT COUNT(1), SUM(c.n * 2) FROM c", nil)
	require.NoError(t, err)
	got4, err := s4.Eval(items)
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"$1": float64(4), "$2": float64(30)}}, got4)

	// Invalid aggregate combinations fail to parse.
	_, err = Parse("SELECT * FROM c GROUP BY c.pk", nil)
	assert.Error(t, err)
	_, err = Parse("SELECT c.pk, COUNT(1) FROM c", nil)
	assert.Error(t, err)
}

func TestEvalJoinsExistsLikeAndArithmetic(t *testing.T) {
	items := []map[string]any{
		{"id": "1", "name": "Bob", "n": float64(5), "tags": []any{"x", "y"}, "groups": []any{map[string]any{"items": []any{"i1"}}}},
		{"id": "2", "name": "Alice_1%", "n": float64(10), "tags": []any{"z"}, "groups": []any{}},
		{"id": "3", "n": float64(0)},
	}

	// Chained JOIN.
	s, err := Parse("SELECT c.id, it FROM c JOIN g IN c.groups JOIN it IN g.items", nil)
	require.NoError(t, err)
	got, err := s.Eval(items)
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"id": "1", "it": "i1"}}, got)

	// NOT EXISTS.
	s, err = Parse("SELECT VALUE c.id FROM c WHERE NOT EXISTS(SELECT VALUE t FROM t IN c.tags WHERE t = 'x')", nil)
	require.NoError(t, err)
	got, err = s.Eval(items)
	require.NoError(t, err)
	assert.Equal(t, []any{"2", "3"}, got)

	// LIKE with %, _, [...], [^...], ESCAPE, and undefined/non-string exclusion on NOT LIKE.
	likeCases := []struct {
		query string
		want  []any
	}{
		{"SELECT VALUE c.id FROM c WHERE c.name LIKE 'B_b'", []any{"1"}},
		{"SELECT VALUE c.id FROM c WHERE c.name LIKE '[A-B]%'", []any{"1", "2"}},
		{"SELECT VALUE c.id FROM c WHERE c.name LIKE '[^B]%'", []any{"2"}},
		{"SELECT VALUE c.id FROM c WHERE c.name LIKE 'Alice!_1!%' ESCAPE '!'", []any{"2"}},
		{"SELECT VALUE c.id FROM c WHERE c.name NOT LIKE 'B%'", []any{"2"}},
	}

	for _, tc := range likeCases {
		st, perr := Parse(tc.query, nil)
		require.NoError(t, perr, tc.query)

		res, eerr := st.Eval(items)
		require.NoError(t, eerr, tc.query)
		assert.Equal(t, tc.want, res, tc.query)
	}

	// Arithmetic, unary minus, no-space subtraction, precedence, parentheses, div-by-zero undefined.
	s, err = Parse("SELECT (c.n-1)*2 AS calc, 10 / c.n AS div FROM c WHERE c.n > -1 AND c.id IN ('1', '3')", nil)
	require.NoError(t, err)
	got, err = s.Eval(items)
	require.NoError(t, err)
	assert.Equal(t, []any{
		map[string]any{"calc": float64(8), "div": float64(2)},
		map[string]any{"calc": float64(-2)},
	}, got)

	// Literal object omits undefined fields; ARRAY_CONTAINS distinguishes partial match from equality.
	items[0]["groups"] = []any{map[string]any{"items": []any{"i1"}, "extra": "v"}}

	s, err = Parse("SELECT VALUE {'a': c.name, 'b': c.missing, 'c': [1, c.n]} FROM c WHERE c.id = '3'", nil)
	require.NoError(t, err)
	got, err = s.Eval(items)
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"c": []any{float64(1), float64(0)}}}, got)

	s, err = Parse("SELECT VALUE ARRAY_CONTAINS(c.groups, {'items': ['i1']}, true) FROM c WHERE c.id = '1'", nil)
	require.NoError(t, err)
	got, err = s.Eval(items)
	require.NoError(t, err)
	assert.Equal(t, []any{true}, got)

	s, err = Parse("SELECT VALUE ARRAY_CONTAINS(c.groups, {'items': ['i1']}, false) FROM c WHERE c.id = '1'", nil)
	require.NoError(t, err)
	got, err = s.Eval(items)
	require.NoError(t, err)
	assert.Equal(t, []any{false}, got)

	// Invalid CONCAT arity and unknown function fail.
	_, err = Parse("SELECT VALUE CONCAT('onlyone') FROM c", nil)
	assert.Error(t, err)
	_, err = Parse("SELECT VALUE UNKNOWN_FN(c.n) FROM c", nil)
	assert.Error(t, err)
}

func TestEvalLikeUnicodeAndBadEscape(t *testing.T) {
	items := []map[string]any{{"id": "1", "s": "café"}}
	st, err := Parse("SELECT VALUE c.id FROM c WHERE c.s LIKE 'caf_'", nil)
	require.NoError(t, err)
	got, err := st.Eval(items)
	require.NoError(t, err)
	assert.Equal(t, []any{"1"}, got)

	bad, err := Parse("SELECT VALUE c.id FROM c WHERE c.s LIKE 'caf%' ESCAPE 'ab'", nil)
	require.NoError(t, err)
	_, err = bad.Eval(items)
	assert.Error(t, err)
}

func TestEvalCodeRabbitRegressions(t *testing.T) {
	items := []map[string]any{
		{"id": "1", "pk": "a", "n": float64(5), "tags": []any{"x", "y"}},
		{"id": "2", "pk": "b", "n": float64(2), "tags": []any{"z"}},
	}

	// Top-level FROM ... IN expands arrays and cannot page by document.
	s, err := Parse("SELECT VALUE t FROM t IN c.tags", nil)
	require.NoError(t, err)
	assert.False(t, s.PagesByDocument())
	got, err := s.Eval(items)
	require.NoError(t, err)
	assert.Equal(t, []any{"x", "y", "z"}, got)

	// SELECT * with JOIN and duplicate JOIN aliases are rejected.
	_, err = Parse("SELECT * FROM c JOIN t IN c.tags", nil)
	assert.Error(t, err)
	_, err = Parse("SELECT c.id FROM c JOIN c IN c.tags", nil)
	assert.Error(t, err)
	_, err = Parse("SELECT c.id FROM c JOIN t IN c.tags JOIN t IN c.tags", nil)
	assert.Error(t, err)

	// GROUP BY validates projections and matches object/array keys structurally.
	_, err = Parse("SELECT c.pk, c.n FROM c GROUP BY c.pk", nil)
	assert.Error(t, err)
	_, err = Parse("SELECT VALUE c.n FROM c GROUP BY c.pk", nil)
	assert.Error(t, err)
	_, err = Parse("SELECT VALUE COUNT(c.n) + c.n FROM c", nil)
	assert.Error(t, err)

	s, err = Parse("SELECT VALUE {'k': c.pk} FROM c GROUP BY {'k': c.pk}", nil)
	require.NoError(t, err)
	got, err = s.Eval(items)
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"k": "a"}, map[string]any{"k": "b"}}, got)

	// Explicit VALUE object preserves [{}] when undefined fields are omitted; bare field object returns [].
	s, err = Parse("SELECT VALUE {'a': SUM(c.n)} FROM c", nil)
	require.NoError(t, err)
	got, err = s.Eval(nil)
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{}}, got)

	// SUM/AVG return undefined if any defined value is non-numeric.
	mixedSum := []map[string]any{{"v": float64(1)}, {"v": "bad"}}
	s, err = Parse("SELECT VALUE SUM(c.v) FROM c", nil)
	require.NoError(t, err)
	got, err = s.Eval(mixedSum)
	require.NoError(t, err)
	assert.Empty(t, got)

	// MIN/MAX obey Cosmos scalar precedence regardless of input order; non-scalars yield undefined.
	for _, docs := range [][]map[string]any{
		{{"v": float64(2)}, {"v": "z"}},
		{{"v": "z"}, {"v": float64(2)}},
	} {
		sMin, perr := Parse("SELECT VALUE MIN(c.v) FROM c", nil)
		require.NoError(t, perr)
		gotMin, eerr := sMin.Eval(docs)
		require.NoError(t, eerr)
		assert.Equal(t, []any{float64(2)}, gotMin)

		sMax, perr := Parse("SELECT VALUE MAX(c.v) FROM c", nil)
		require.NoError(t, perr)
		gotMax, eerr := sMax.Eval(docs)
		require.NoError(t, eerr)
		assert.Equal(t, []any{"z"}, gotMax)
	}

	sMinObj, err := Parse("SELECT VALUE MIN(c.v) FROM c", nil)
	require.NoError(t, err)
	gotObj, err := sMinObj.Eval([]map[string]any{{"v": map[string]any{"k": "v"}}, {"v": float64(1)}})
	require.NoError(t, err)
	assert.Empty(t, gotObj)

	// EXISTS works in projections and without FROM.
	s, err = Parse("SELECT c.id, EXISTS(SELECT VALUE c.pk) AS hasPK FROM c WHERE EXISTS(SELECT VALUE c.pk)", nil)
	require.NoError(t, err)
	got, err = s.Eval(items[:1])
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"id": "1", "hasPK": true}}, got)

	// COUNT(1 + 1) parses as an expression rather than COUNT(*).
	s, err = Parse("SELECT VALUE COUNT(1 + 1) FROM c", nil)
	require.NoError(t, err)
	got, err = s.Eval(items)
	require.NoError(t, err)
	assert.Equal(t, []any{float64(2)}, got)

	// Linear parsing on deeply nested parentheses and linear LIKE compilation on many unclosed '['.
	const depth = 500
	deep := "SELECT VALUE c.id FROM c WHERE "
	for range depth {
		deep += "("
	}
	deep += "c.n"
	for range depth {
		deep += ")"
	}
	deep += " = 5"

	s, err = Parse(deep, nil)
	require.NoError(t, err)
	got, err = s.Eval(items)
	require.NoError(t, err)
	assert.Equal(t, []any{"1"}, got)

	brackets := ""
	for range 2000 {
		brackets += "["
	}

	ok, err := matchLike(brackets, brackets, "", false)
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestQueryReviewRegressions(t *testing.T) {
	for _, query := range []string{
		"SELECT c.id FROM c WHERE NOT IS_DEFINED(name)",
		"SELECT c.id FROM c WHERE id='1'",
		"SELECT c.pk, COUNT(1) FROM c GROUP BY c.pk ORDER BY COUNT(1)",
		"SELECT c.pk, EXISTS(SELECT VALUE c.id) AS e FROM c GROUP BY c.pk",
		"SELECT VALUE EXISTS(SELECT VALUE bad.id) FROM c",
	} {
		_, err := Parse(query, nil)
		require.Error(t, err, query)
	}
	items := []map[string]any{{"n": float64(10)}, {"n": float64(1)}, {"n": float64(1)}, {"n": "x"}, {}, {"n": false}}
	for query, want := range map[string][]any{
		"SELECT DISTINCT TOP 3 VALUE c.n FROM c ORDER BY c.n":          []any{false, float64(1), float64(10)},
		"SELECT VALUE c.n FROM c WHERE c.n BETWEEN 1 AND 10":           []any{float64(10), float64(1), float64(1)},
		"SELECT VALUE c.n FROM c WHERE EXISTS(SELECT VALUE undefined)": []any{},
	} {
		stmt, err := Parse(query, nil)
		require.NoError(t, err)
		got, err := stmt.Eval(items)
		require.NoError(t, err)
		assert.Equal(t, want, got, query)
	}
	stmt, err := Parse("SELECT VALUE c.n*c.n FROM c", nil)
	require.NoError(t, err)
	rows, err := stmt.Eval([]map[string]any{{"n": 1e200}})
	require.NoError(t, err)
	assert.Empty(t, rows)
	stmt, err = Parse("SELECT VALUE t FROM t IN c.tags WHERE t='x'", nil)
	require.NoError(t, err)
	ok, err := stmt.EvalWhere(map[string]any{"tags": []any{"x"}})
	require.NoError(t, err)
	assert.True(t, ok)
}
