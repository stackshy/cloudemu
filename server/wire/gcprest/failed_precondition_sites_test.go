package gcprest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// sitesHeader explains the golden to whoever has to classify a new site.
const sitesHeader = `# Every place that builds a FailedPrecondition or Aborted error a Google API can answer.
# package function | code | reason | answer | message
#
# A stale etag is Aborted (409). A failed precondition is a 400 unless its reason
# has another documented status. Check a new line against the API reference, then
# rewrite the file with: go test ./server/wire/gcprest -run TestFailedPreconditionSitesGolden -update
`

// TestFailedPreconditionSitesGolden lists every FailedPrecondition and Aborted
// error of the packages behind the Google APIs with the answer it gets, so a
// new one is classified before it reaches a client.
func TestFailedPreconditionSitesGolden(t *testing.T) {
	servetest.CheckPreconditionSites(t, "testdata/failed_precondition_sites.golden", *updateErrorsGolden, &servetest.PreconditionSites{
		Header: sitesHeader,
		Module: "../../..",
		Roots:  []string{"providers/gcp", "server/gcp"},
		Codec:  "server/wire/gcprest",
		OwnTable: func(src string) bool {
			return strings.Contains(src, "wire.Table[gcprest.Entry]") && strings.Contains(src, "Reasons:")
		},
		Answer: func(err error) string {
			e := Errors().Resolve(err)

			return fmt.Sprintf("%d %s", e.HTTP, e.Reason)
		},
	})
}
