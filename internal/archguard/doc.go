// Package archguard holds the static architecture guards: Go tests named
// TestGuard<Name> that parse the repository with go/parser and fail when a
// rule from docs/architecture.md is broken. The package has no production
// code; every guard lives in a _test.go file and is listed in the "Rules and
// guards" table of docs/architecture.md.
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
// debt, lock or drift line, or a higher count, against the base branch.
//
// The layering scanners match by name: a .Go call is taken as a goroutine
// whatever its receiver, an error constructor is a call whose name contains
// "err", and a value that reaches time.Now, http.Status* or an http.Client
// through a variable or another package is not seen.
//
// The state scanners know the same shapes. Snapshot coverage counts a field
// as saved when any selector with its name is read in the Snapshot call
// graph, so a same-named field of another type hides a miss. The lock scanner
// follows only top-level Lock and Unlock statements of one function, and
// calls through the receiver's own methods; a lock taken in a helper is not
// seen. The write-through-Get scanner follows the variable Get binds, not a
// copy of it. Operation stores are found by type and field names.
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
