package monitor

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	insightsdriver "github.com/stackshy/cloudemu/v2/services/insights/driver"
)

// errorTable holds the ARM codes Azure Monitor answers its validation errors with.
func errorTable() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{Reasons: map[string]azurearm.Entry{
		insightsdriver.ReasonInvalidDefinition: {Status: http.StatusBadRequest, Code: "BadRequest"},
		insightsdriver.ReasonInvalidDataFlow:   {Status: http.StatusBadRequest, Code: "InvalidPayload"},
	}})
}

// writeErr writes a store error.
func writeErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, errorTable(), err)
}
