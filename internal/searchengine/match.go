package searchengine

import (
	"maps"
	"math"
	"math/bits"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// BM25 parameters, the OpenSearch defaults.
const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

// fieldStats are the BM25 collection statistics of a field.
type fieldStats struct {
	docs   int     // documents with the field
	avgLen float64 // mean number of terms
}

// stats scans the index once for a field's statistics and for how many
// documents hold each of the terms.
func (q *queryCompiler) stats(f *field, terms []string) (s fieldStats, docFreq map[string]int) {
	docFreq = make(map[string]int, len(terms))
	for _, t := range terms {
		docFreq[t] = 0
	}

	total := 0

	for _, d := range q.x.Docs {
		fd := d.Fields[f.name]
		if fd == nil || len(fd.tokens) == 0 {
			continue
		}

		s.docs++

		seen := make(map[string]bool, len(terms))

		for _, t := range fd.tokens {
			if _, wanted := docFreq[t.term]; wanted && !seen[t.term] {
				seen[t.term] = true
				docFreq[t.term]++
			}
		}

		if f.kind == kindText {
			total += len(fd.tokens)
		} else {
			total += distinctTerms(fd)
		}
	}

	if s.docs > 0 {
		s.avgLen = float64(total) / float64(s.docs)
	}

	return s, docFreq
}

func distinctTerms(fd *fieldData) int {
	if len(fd.tokens) <= 1 {
		return len(fd.tokens)
	}

	seen := make(map[string]bool, len(fd.tokens))
	for _, t := range fd.tokens {
		seen[t.term] = true
	}

	return len(seen)
}

// idf is the BM25 inverse document frequency.
func (s fieldStats) idf(docFreq int) float64 {
	const half = 0.5

	return math.Log(1 + (float64(s.docs)-float64(docFreq)+half)/(float64(docFreq)+half))
}

// termWeight scores freq occurrences of a term in a field of the document.
func (s fieldStats) termWeight(f *field, fd *fieldData, idf float64, freq int) float64 {
	length := 1

	if f.kind == kindText && !f.noNorms {
		length = storedLength(len(fd.tokens))
	}

	norm := bm25K1 * (1 - bm25B + bm25B*float64(length)/s.avgLen)

	return idf * float64(freq) / (float64(freq) + norm)
}

// storedLength is the field length after Lucene's one-byte encoding, which is
// exact up to 40 and keeps 4 significant bits of the rest.
func storedLength(n int) int {
	const (
		exact        = 24
		mantissaBits = 4
	)

	if n < exact {
		return n
	}

	v := uint(n - exact)
	if shift := bits.Len(v) - mantissaBits; shift > 0 {
		v = v >> shift << shift
	}

	return exact + int(v)
}

// scoredTerms matches documents holding at least need of the terms and scores
// them with BM25. A repeated term counts each time.
func (q *queryCompiler) scoredTerms(f *field, terms []string, boost float64, need int) matcher {
	stats, docFreq := q.stats(f, terms)

	return func(d *Document) (score float64, ok bool) {
		fd := d.Fields[f.name]
		if fd == nil {
			return 0, false
		}

		matched := 0

		for _, t := range terms {
			freq := fd.count(t)
			if freq == 0 {
				continue
			}

			matched++

			if f.kind != kindText {
				freq = 1 // only text fields record frequencies
			}

			score += stats.termWeight(f, fd, stats.idf(docFreq[t]), freq)
		}

		return score * boost * q.scale, matched > 0 && matched >= need
	}
}

func (fd *fieldData) count(term string) int {
	n := 0

	for _, t := range fd.tokens {
		if t.term == term {
			n++
		}
	}

	return n
}

// matchQuery runs the match and match_phrase queries.
func (q *queryCompiler) matchQuery(name string, body map[string]any) (matcher, error) {
	var allowed []string
	if name == queryMatch {
		allowed = []string{keyOperator, keyMinMatch}
	}

	c, err := parseClause(name, keyQuery, body, allowed...)
	if err != nil {
		return nil, err
	}

	return q.matchField(c.field, c.params, c.boost, name == queryMatchPhrase)
}

// matchField matches one field against the query text in params.
func (q *queryCompiler) matchField(name string, params map[string]any, boost float64, phrase bool) (matcher, error) {
	if name == fieldID {
		return q.idMatcher(stringList(params[keyQuery]), boost), nil
	}

	f, err := q.lookup(name)
	if err != nil || f == nil {
		return matchNone, err
	}

	if f.kind != kindText {
		return q.exact(f, params[keyQuery], boost)
	}

	return q.matchText(f, params, boost, phrase)
}

func (q *queryCompiler) matchText(f *field, params map[string]any, boost float64, phrase bool) (matcher, error) {
	analyzer := f.searchAnalyzer
	if phrase {
		analyzer = f.quoteAnalyzer
	}

	terms := analyze(analyzer, scalarString(params[keyQuery]))

	need, err := neededTerms(params, len(terms))

	switch {
	case err != nil:
		return nil, err
	case len(terms) == 0:
		return matchNone, nil
	case phrase && len(terms) > 1:
		q.last = clauseShape{leaves: 1} // one clause, however many terms it has

		return q.phrase(f, terms, boost), nil
	case len(terms) > maxClauseCount:
		return nil, q.x.shardError("failed to create query: maxClauseCount is set to %d", maxClauseCount)
	default:
		q.last = termsShape(distinct(terms), need, boost)

		return q.scoredTerms(f, terms, boost, need), nil
	}
}

// neededTerms is how many of n query terms a document must hold.
func neededTerms(params map[string]any, n int) (int, error) {
	and, err := operatorAnd(params)
	if err != nil {
		return 0, err
	}

	raw, ok := params[keyMinMatch]

	switch {
	case and:
		return n, nil
	case ok:
		return minimumMatch(scalarString(raw), n)
	default:
		return 1, nil
	}
}

func operatorAnd(params map[string]any) (bool, error) {
	raw, ok := params[keyOperator]
	if !ok {
		return false, nil
	}

	switch s := strings.ToLower(scalarString(raw)); s {
	case "and":
		return true, nil
	case "or":
		return false, nil
	default:
		return false, illegal("No enum constant org.opensearch.index.query.Operator.%s", strings.ToUpper(s))
	}
}

// phrase matches the terms at consecutive positions.
func (q *queryCompiler) phrase(f *field, terms []string, boost float64) matcher {
	stats, docFreq := q.stats(f, terms)

	idf := 0.0
	for _, t := range terms {
		idf += stats.idf(docFreq[t])
	}

	p := newPhrase(terms)

	return func(d *Document) (float64, bool) {
		fd := d.Fields[f.name]
		if fd == nil {
			return 0, false
		}

		freq := p.count(fd.tokens)
		if freq == 0 {
			return 0, false
		}

		return boost * q.scale * stats.termWeight(f, fd, idf, freq), true
	}
}

// phrase finds terms in a row with one walk over the tokens (Knuth, Morris and
// Pratt), however often the terms repeat.
type phrase struct {
	terms []string
	// border holds, for each length of a partial match, the longest shorter
	// start of the phrase that the partial match ends with.
	border []int
}

func newPhrase(terms []string) *phrase {
	p := &phrase{terms: terms, border: make([]int, len(terms)+1)}

	for i := 1; i < len(terms); i++ {
		p.border[i+1] = p.next(p.border[i], terms[i])
	}

	return p
}

// next is the length of the partial match after a term that follows one of
// length n.
func (p *phrase) next(n int, term string) int {
	for n > 0 && (n == len(p.terms) || p.terms[n] != term) {
		n = p.border[n]
	}

	if p.terms[n] == term {
		n++
	}

	return n
}

// count counts the places the terms occur in a row. Tokens are stored in
// position order, one per position.
func (p *phrase) count(tokens []token) int {
	found, n := 0, 0

	for i, t := range tokens {
		if i > 0 && t.pos != tokens[i-1].pos+1 {
			n = 0 // a gap, such as the one between two values
		}

		if n = p.next(n, t.term); n == len(p.terms) {
			found++
		}
	}

	return found
}

// Kinds of multi_match.
const (
	multiBest   = "best_fields"
	multiMost   = "most_fields"
	multiPhrase = "phrase"
)

// checkMultiMatch checks the values of a multi_match query. Only its fields are
// a list.
func checkMultiMatch(body map[string]any) error {
	if body[keyQuery] == nil {
		return parsing("No text specified for multi_match query")
	}

	single := maps.Clone(body)
	delete(single, keyFields)

	return onlyScalars("multi_match", single)
}

func (q *queryCompiler) multiMatch(body map[string]any) (matcher, error) {
	if err := onlyKeys("multi_match", body, keyQuery, keyFields, keyType, keyOperator, keyMinMatch, "tie_breaker", keyBoost); err != nil {
		return nil, err
	}

	if err := checkMultiMatch(body); err != nil {
		return nil, err
	}

	kind := multiBest
	if raw, ok := body[keyType]; ok {
		kind = scalarString(raw)
	}

	if !slices.Contains([]string{multiBest, multiMost, multiPhrase}, kind) {
		return nil, driver.Unsupported("the multi_match type [%s]", kind)
	}

	boost, err := readBoost(body)
	if err != nil {
		return nil, err
	}

	matchers, err := q.multiFields(body, kind == multiPhrase)
	if err != nil {
		return nil, err
	}

	tie := 0.0

	if raw, ok := body["tie_breaker"]; ok {
		if tie, err = parseBoost(scalarString(raw)); err != nil {
			return nil, err
		}
	}

	if kind == multiMost {
		tie = 1
	}

	return bestOf(matchers, boost, tie), nil
}

func (q *queryCompiler) multiFields(body map[string]any, phrase bool) ([]matcher, error) {
	fields := stringList(body[keyFields])
	if len(fields) == 0 {
		return nil, driver.Unsupported("a multi_match query without [fields]")
	}

	out := make([]matcher, 0, len(fields))
	leaves := 0

	for _, spec := range fields {
		name, weight, weighted := strings.Cut(spec, "^")
		if strings.Contains(name, "*") {
			return nil, driver.Unsupported("a wildcard in the multi_match field [%s]", name)
		}

		boost := 1.0

		if weighted {
			b, err := parseBoost(weight)
			if err != nil {
				return nil, err
			}

			boost = b
		}

		q.last = clauseShape{}

		m, err := q.matchField(name, body, boost, phrase)
		if err != nil {
			return nil, err
		}

		out = append(out, m)
		leaves += q.last.leaves
	}

	q.last = clauseShape{leaves: leaves}

	return out, nil
}

// bestOf scores a document with its best field, plus tie times the others.
func bestOf(matchers []matcher, boost, tie float64) matcher {
	return func(d *Document) (float64, bool) {
		best, sum, ok := 0.0, 0.0, false

		for _, m := range matchers {
			if s, hit := m(d); hit {
				ok = true
				sum += s
				best = max(best, s)
			}
		}

		return boost * (best + tie*(sum-best)), ok
	}
}
