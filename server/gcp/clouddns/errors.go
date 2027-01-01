package clouddns

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
)

const statusFailedPrecondition = "FAILED_PRECONDITION"

// errorTable holds the reasons only Cloud DNS answers.
func errorTable() wire.Table[gcprest.Entry] {
	return gcprest.Errors().With(wire.Table[gcprest.Entry]{Reasons: map[string]gcprest.Entry{
		dnsdriver.ReasonCNAMEConflict: {
			HTTP: http.StatusBadRequest, Status: statusFailedPrecondition, Reason: "cnameResourceRecordSetConflict",
		},
		dnsdriver.ReasonZoneNotEmpty: {
			HTTP: http.StatusBadRequest, Status: statusFailedPrecondition, Reason: dnsdriver.ReasonZoneNotEmpty,
		},
	}})
}
