// Package archguard holds the static architecture guards: Go tests named
// TestGuard<Name> that parse the repository with go/parser and fail when a
// rule from internal/archguard/RULES.md is broken. The package has no production
// code; every guard lives in a _test.go file and is listed in the "Rules and
// guards" table of internal/archguard/RULES.md.
//
// The scanners know syntax only (go/parser and go/ast, no type checking), so
// they match the shapes the rules name: a "serve" literal as the first
// element of a []string literal or as the first argument after the binary in
// exec.Command, a servetest.Gap literal with an Issues list. A value built in
// another function or passed through a variable is not seen.
//
// Ratchet files live in testdata/<rule>.txt, one key per line:
// path<TAB>class<TAB>issue<TAB>note, sorted, with a fifth field <TAB>N when
// the key holds N sites (N >= 2). A debt or lock line names an open issue and
// the commit that removes it; an allow line, a drift line, a stage line and a
// line of a class a guard names for its own sites (transient, derived, static
// and so on) has "-" and a reason.
// The path is a file, a package directory, a struct (path:Type) or the
// top-level declaration that holds the site (path:Func, path:Type.Method,
// path:var), so editing other code does not move a line. A new site in a
// declaration that already has a line raises its site count past the line's
// and fails. go test -update removes stale lines and lowers counts, and never
// adds a line or raises a count. TestGuardRatchetsOnlyShrink fails a new
// debt, lock or drift line, or a higher count, against the base branch. An
// allow-class line pays only for its own site after a move or a rename. The
// other guards of baseGuards compare with the base branch as well: guards,
// lint settings, proven compat cells and row minimums only grow.
//
// The layering scanners match by name: a .Go call is taken as a goroutine
// whatever its receiver, an error constructor is a call whose name contains
// "err", and a value that reaches time.Now, http.Status* or an http.Client
// through a variable or another package is not seen.
//
// The state scanners know the same shapes. Snapshot coverage counts a field
// as saved when any selector with its name is read in the Snapshot call
// graph, so a same-named field of another type hides a miss. The server state
// scanner reports a write through a promoted field under the embedded struct
// when the same package declares it; a struct embedded from another package
// is not seen. The lock scanner
// follows only top-level Lock and Unlock statements of one function, and
// calls through the receiver's own methods; a lock taken in a helper is not
// seen. Operation stores are found by type and field names.
//
// The write-through-Get scanner reads one package at a time. It tracks the
// names a store value is bound to (an assignment, a range, a callback
// parameter, a same-package getter), the paths derived from them, and per
// function which parameters and receivers it writes, grown to a fixpoint
// inside the package. It does not see: a write in
// another package (no cross-package summaries), a call through an interface
// or a function value, reflection, a value passed through a channel or kept
// in a struct literal, a store reached through a method result or a
// parameter instead of a field, a method promoted from an embedded type, an
// append that writes into a shared backing array, and a pointer field of a
// type declared in another package reached from a value-store copy. The
// race-built serve rows L01a, L01b and L01c and the library crash child L03
// cover these paths at run time. The stored-type scanner follows types of
// providers/** and services/**; it does not look inside other packages'
// types (beyond the sync, sync/atomic, context and time types it names) or
// behind interfaces.
//
// The handler rule scanner knows a rule by the error it creates or the
// constant it fills in, and exempts one by the condition it runs under, never
// by its wording. A rule that answers only true or false, one that silently
// changes a value, and one hidden behind a value of another package are seen
// only where the refusal is written. A check helper counts at its calls when
// it returns nothing but a verdict (an error or a bool) and tests only its
// plain parameters; a helper that also returns the decoded value, or reads the
// handler's state, counts only inside. A default in a struct literal is not
// seen, and a 404 under a condition on a part of the URL path passes as an
// unknown route. Counts are per package, so a rule that replaces another one
// in the same package passes.
package archguard
