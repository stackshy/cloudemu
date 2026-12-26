package clouddns

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
)

// errorTable holds the reasons only Cloud DNS answers.
func errorTable() wire.Table[gcprest.Entry] {
	refused := func(reason string) gcprest.Entry {
		return gcprest.Entry{HTTP: http.StatusBadRequest, Status: "FAILED_PRECONDITION", Reason: reason}
	}

	return gcprest.Errors().With(wire.Table[gcprest.Entry]{Reasons: map[string]gcprest.Entry{
		dnsdriver.ReasonCNAMEConflict: refused("cnameResourceRecordSetConflict"),
		dnsdriver.ReasonZoneNotEmpty:  refused(dnsdriver.ReasonZoneNotEmpty),
	}})
}
