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
// Ratchet files live in testdata/<rule>.txt, one site per line:
// path<TAB>class<TAB>issue<TAB>note, sorted. A debt or lock line names an open
// issue and the commit that removes it; an allow line has "-" and a reason.
package archguard
