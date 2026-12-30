package driver

import "strings"

// BlockingWrite returns the lock among locks that blocks a write, if any: only
// ReadOnly does.
func BlockingWrite(locks []Lock) (Lock, bool) {
	return tightest(locks, func(level string) bool { return strings.EqualFold(level, LevelReadOnly) })
}

// BlockingDelete returns the lock among locks that blocks a delete, if any: both
// levels do.
func BlockingDelete(locks []Lock) (Lock, bool) {
	return tightest(locks, func(level string) bool {
		return strings.EqualFold(level, LevelCanNotDelete) || strings.EqualFold(level, LevelReadOnly)
	})
}

// tightest returns the blocking lock with the longest scope, which gives the
// most faithful error message. Ties break by scope then name, so the choice is
// stable.
func tightest(locks []Lock, blocks func(level string) bool) (best Lock, found bool) {
	for _, l := range locks {
		if blocks(l.Level) && (!found || moreSpecific(&l, &best)) {
			best, found = l, true
		}
	}

	return best, found
}

func moreSpecific(a, b *Lock) bool {
	if len(a.Scope) != len(b.Scope) {
		return len(a.Scope) > len(b.Scope)
	}

	if a.Scope != b.Scope {
		return a.Scope < b.Scope
	}

	return a.Name < b.Name
}
