package aro

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/aro/driver"
)

// errorTable holds the codes the ARO resource provider answers differently: a
// change of an immutable property is a 400.
func errorTable() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{Reasons: map[string]azurearm.Entry{
		driver.ReasonPropertyChangeNotAllowed: {Status: http.StatusBadRequest, Code: driver.ReasonPropertyChangeNotAllowed},
	}})
}

// writeErr writes err as the ARO resource provider answers it.
func writeErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, errorTable(), err)
}
