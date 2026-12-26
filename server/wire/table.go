package wire

import (
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Table maps a cloudemu error onto one protocol's wire entry, such as a
// status and an error code. Each codec keeps one table so the status and the
// envelope of an error are chosen in one place.
type Table[E any] struct {
	// Codes holds an entry for every code in cerrors.Codes().
	Codes map[cerrors.Code]E
	// Reasons holds the documented reasons that answer differently from
	// their code, for example 412 where the code alone gives 409.
	Reasons map[string]E
}

// Reasons returns the entries of the reasons that are wire codes themselves,
// listed by the status they answer with.
func Reasons[E any](codes map[int][]string, entry func(status int, code string) E) map[string]E {
	out := map[string]E{}

	for status, names := range codes {
		for _, name := range names {
			out[name] = entry(status, name)
		}
	}

	return out
}

// Resolve returns the reason's entry, else the code's entry, else the entry
// for Internal. An error that is not a cloudemu error resolves as Internal.
func (t Table[E]) Resolve(err error) E {
	if reason := cerrors.ReasonOf(err); reason != "" {
		if e, ok := t.Reasons[reason]; ok {
			return e
		}
	}

	if e, ok := t.Codes[cerrors.GetCode(err)]; ok {
		return e
	}

	return t.Codes[cerrors.Internal]
}

// With returns a new table where the entries of svc replace those of t. A
// service passes its own overrides; t is left unchanged.
func (t Table[E]) With(svc Table[E]) Table[E] {
	out := Table[E]{
		Codes:   make(map[cerrors.Code]E, len(t.Codes)+len(svc.Codes)),
		Reasons: make(map[string]E, len(t.Reasons)+len(svc.Reasons)),
	}

	maps.Copy(out.Codes, t.Codes)
	maps.Copy(out.Codes, svc.Codes)
	maps.Copy(out.Reasons, t.Reasons)
	maps.Copy(out.Reasons, svc.Reasons)

	return out
}

// WithReason returns err with the documented reason name, for a provider error
// that keeps the name outside the cloudemu error. An empty name changes nothing.
func WithReason(err error, name string) error {
	if name == "" {
		return err
	}

	return cerrors.NewReason(cerrors.GetCode(err), name, cerrors.Message(err))
}
