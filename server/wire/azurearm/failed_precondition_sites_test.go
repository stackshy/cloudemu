package azurearm_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// sitesHeader explains the golden to whoever has to classify a new site.
const sitesHeader = `# Every place that builds a FailedPrecondition or Aborted error an Azure API can answer.
# package function | code | reason | answer | message
#
# A stale etag is Aborted (412). A failed precondition is a 409 Conflict unless its
# reason has another documented status. Check a new line against the REST reference, then
# rewrite the file with: go test ./server/wire/azurearm -run TestFailedPreconditionSitesGolden -update
`

// TestFailedPreconditionSitesGolden lists every FailedPrecondition and Aborted
// error of the packages behind the Azure APIs with the answer it gets, so a
// new one is classified before it reaches a client.
func TestFailedPreconditionSitesGolden(t *testing.T) {
	ownAnswer := regexp.MustCompile(`cerrors\.(FailedPrecondition|Aborted): |Reasons: |\.Reasons\[`)

	servetest.CheckPreconditionSites(t, "testdata/failed_precondition_sites.golden", *updateErrorsGolden, &servetest.PreconditionSites{
		Header: sitesHeader,
		Module: "../../..",
		Roots:  []string{"providers/azure", "server/azure"},
		Codec:  "server/wire/azurearm",
		OwnTable: func(src string) bool {
			return strings.Contains(src, "wire.Table[") && ownAnswer.MatchString(src)
		},
		Answer: func(err error) string {
			e := azurearm.Errors().Resolve(err)

			return fmt.Sprintf("%d %s", e.Status, e.Code)
		},
	})
}
