// Package servetest runs CloudEmu the way a user does, for real-user tests.
//
// It starts the cloudemu binary, or the Docker image when CLOUDEMU_IMAGE is
// set, with its own ports, run directory, Azure certificate and state file,
// waits until every listener answers, and stops it at the end of the test. On top of that it
// gives tests the pieces every real-user suite shares: the admin client for
// /_cloudemu, the environment for real CLIs, the CI leg and skip rules, the
// log scan for panics and data races, and Gap, the one way to mark a row that
// fails today because of an open architecture issue.
//
// The package imports the standard library only, so contrib/terraform can use
// it without a new go.mod line. It is test support: the cloudemu binary and
// the library never import it (TestGuardLeanBuildsHaveNoTestSupport).
//
// Skips always print one of the fixed markers servetest-skip(other-leg),
// servetest-skip(other-mode), servetest-skip(real-user-job),
// servetest-skip(heavy), servetest-skip(tool-missing) or
// servetest-skip(short), so CI can tell an allowed skip from a hidden one.
package servetest
