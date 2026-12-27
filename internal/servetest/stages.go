package servetest

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/server"
)

// CheckStages checks the adapters a cloud puts behind the stages of the
// pipeline. want gives the type of each stage's adapter as %T prints it, so a
// stage cannot turn into a no-op unnoticed. An adapter that says its cloud
// does not model a stage must name a row of the Deferrals table whose
// Where names dir, the server package of the cloud.
func CheckStages(tb testing.TB, g *server.Gates, dir string, want map[server.Stage]string) {
	tb.Helper()

	got := map[server.Stage]string{
		server.StageAuthenticate: fmt.Sprintf("%T", g.Authenticators[g.DefaultAuth]),
		server.StageAdmit:        fmt.Sprintf("%T", g.Admit),
		server.StageScope:        fmt.Sprintf("%T", g.Scope),
		server.StageAuthorize:    fmt.Sprintf("%T", g.Authorize),
		server.StageContainers:   fmt.Sprintf("%T", g.Containers),
		server.StageLocks:        fmt.Sprintf("%T", g.Locks),
		"audit":                  fmt.Sprintf("%T", g.Audit),
	}

	for stage, typ := range got {
		if typ != want[stage] {
			tb.Errorf("%s runs %s in the %s stage, want %s: the adapters of a cloud are listed in its gates_test.go",
				g.Cloud, typ, stage, want[stage])
		}
	}

	if a, ok := g.Authorize.(server.AuthorizationNotModeled); ok {
		deferralNames(tb, a.Deferral, dir)
	}

	if a, ok := g.Audit.(server.NoAudit); ok {
		deferralNames(tb, a.Deferral, dir)
	}
}

// CheckAudited checks which stages a cloud records the requests of that end
// there. g must have a backend to record in.
func CheckAudited(tb testing.TB, g *server.Gates, want ...server.Stage) {
	tb.Helper()

	var got []server.Stage

	for _, s := range []server.Stage{
		server.StageRoute, server.StageAuthenticate, server.StageAdmit, server.StageScope, server.StageAuthorize,
		server.StageContainers, server.StageLocks, server.StageHandler,
	} {
		if g.Audit.Records(s) {
			got = append(got, s)
		}
	}

	if !slices.Equal(got, want) {
		tb.Errorf("%s records requests that end at %v, want %v", g.Cloud, got, want)
	}
}

func deferralNames(tb testing.TB, id, dir string) {
	tb.Helper()

	rows, err := Deferrals()
	if err != nil {
		tb.Fatal(err)
	}

	for i := range rows {
		if rows[i].ID != id {
			continue
		}

		if !strings.Contains(rows[i].Where, dir+"/") {
			tb.Errorf("Deferrals row %s does not name %s in Where", id, dir)
		}

		return
	}

	tb.Errorf("%s names the Deferrals row %q, which %s does not have", dir, id, ArchitectureDoc)
}
