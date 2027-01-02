package searchengine

import (
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// OpenSearch counts the clauses of a query twice
// (indices.query.bool.max_clause_count):
//
//   - A bool query, or a match query with several terms, refuses more than
//     maxClauseCount direct clauses while it is built.
//   - Since OpenSearch 2 (Lucene 9), IndexSearcher.rewrite also counts the
//     leaves of the whole simplified query. Lucene 8 has no such check.
//
// The simplification matters for the second count, so clauseShape follows the
// parts of BooleanQuery.rewrite that change it: a clause that can match nothing
// is dropped, as is a bool query left with fewer should clauses than
// minimum_should_match, a repeated clause of one list counts once (but not in a should
// list that needs more than one match), and a disjunction
// inside a should list is merged into it. Every leaf counts as one here.
// OpenSearch counts some numeric and date leaves twice, for the index and for
// the doc values, depending on its version.

// maxLeaves is one more than maxClauseCount: Lucene compares before it counts
// (IndexSearcher.getNumClausesCheckVisitor).
const maxLeaves = maxClauseCount + 1

// clauseShape is what a compiled query adds to the clause count. The zero value
// is a query that can match nothing.
type clauseShape struct {
	leaves int
	// disjuncts is the number of clauses a pure disjunction adds to a should
	// list it is merged into; zero for any other query.
	disjuncts int
}

// boolShape collects the shapes of the clauses of one bool query.
type boolShape struct {
	total     int            // clauses as written, over all lists
	listed    map[string]int // clauses as written, by list
	minShould int            // minimum_should_match, zero without one
	leaves    int
	width     int // direct clauses after merging disjunctions
	optional  int // the part of width that comes from should
	survived  int // should clauses that can match something
	merged    bool
	// dead is set when a required clause can match nothing.
	dead bool
}

func (s *boolShape) add(list string, c clauseShape) {
	if c.leaves == 0 {
		s.dead = s.dead || list == keyMust || list == keyFilter

		return
	}

	s.leaves += c.leaves

	if list != keyShould {
		s.width++

		return
	}

	s.survived++

	n := max(c.disjuncts, 1)
	s.width += n
	s.optional += n
	s.merged = s.merged || c.disjuncts > 0
}

// shape is the bool query as a clause of an outer query.
func (s *boolShape) shape(minShould int, boost float64) clauseShape {
	required := s.listed[keyMust] + s.listed[keyFilter]

	switch {
	case s.dead, s.survived > 0 && s.survived < minShould:
		return clauseShape{}
	case s.total == s.listed[keyMustNot]:
		// OpenSearch adds a match_all to a query that is empty or only negative.
		return clauseShape{leaves: s.leaves + 1}
	case required == 0 && s.optional == 0:
		return clauseShape{}
	}

	out := clauseShape{leaves: s.leaves}
	if s.total == s.listed[keyShould] && minShould <= 1 && boost == 1 {
		out.disjuncts = s.optional
	}

	return out
}

// finishBool records the shape of a compiled bool query, and the error when
// merging its disjunctions overflows it.
func (q *queryCompiler) finishBool(s *boolShape, minShould int, boost float64) {
	q.last = s.shape(minShould, boost)

	// A bool that can match nothing is dropped before its lists are merged.
	if s.merged && !s.dead && minShould <= 1 && s.width > maxClauseCount && q.overflow == nil {
		q.overflow = q.x.tooManyClauses("too_many_clauses", "")
	}
}

// termsShape is the shape of a match on n distinct terms.
func termsShape(n, need int, boost float64) clauseShape {
	out := clauseShape{leaves: n}
	if n > 1 && need <= 1 && boost == 1 {
		out.disjuncts = n
	}

	return out
}

func distinct(terms []string) int {
	set := make(map[string]bool, len(terms))
	for _, t := range terms {
		set[t] = true
	}

	return len(set)
}

// compileQuery compiles a complete query and applies the clause limit to the
// whole of it.
func (q *queryCompiler) compileQuery(raw any) (matcher, error) {
	m, err := q.compile(raw, 0)

	switch {
	case err != nil:
		return nil, err
	case !q.wholeLimit:
		return m, nil
	case q.overflow != nil:
		return nil, q.overflow
	case q.last.leaves > maxLeaves:
		return nil, q.x.tooManyClauses("too_many_nested_clauses", "Query contains too many nested clauses; ")
	}

	return m, nil
}

// tooManyClauses is the error of a shard whose query overflows while Lucene
// rewrites it. OpenSearch does not map that exception, so it is an internal one.
func (x *Index) tooManyClauses(typ, prefix string) *cerrors.Error {
	return driver.NewSearchError(cerrors.Internal, typ, fmt.Sprintf("%smaxClauseCount is set to %d", prefix, maxClauseCount),
		driver.SearchFailure{Shard: true, ShardIndex: x.Name})
}
