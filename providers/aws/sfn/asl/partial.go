package asl

import "encoding/json"

// Parallel and Map run their branches/iterations in order and stop at the first
// failure, so the completed ones are exactly a prefix. A redrive reuses that
// prefix and re-runs only the unsuccessful branches/iterations, as real Step
// Functions does.

// notePartial records the completed prefix of a top-level Parallel/Map that is
// about to fail, as the redrive memo for that state.
func (it *interp) notePartial(st *State, done []any) {
	if it.depth != 1 {
		return
	}

	it.partialState = st.name

	it.partial = append([]any(nil), done...)
}

// takeResumeMemo returns (once) the completed prefix a redrive carries for st.
func (it *interp) takeResumeMemo(st *State) []any {
	if it.depth != 1 || it.resumeState != st.name {
		return nil
	}

	memo := it.resumeMemo
	it.resumeState, it.resumeMemo = "", nil

	return memo
}

// failedPartialJSON is the memo to persist for the failed top-level state.
func (it *interp) failedPartialJSON() string {
	if it.partialState == "" || it.partialState != it.failedState {
		return ""
	}

	b, err := json.Marshal(it.partial)
	if err != nil {
		return ""
	}

	return string(b)
}

func parseMemo(s string) []any {
	if s == "" {
		return nil
	}

	var v []any
	if json.Unmarshal([]byte(s), &v) != nil {
		return nil
	}

	return v
}
