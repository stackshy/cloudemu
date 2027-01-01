package cosmosdb

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// errorTable holds the Cosmos DB answers with a reason of their own.
// https://learn.microsoft.com/en-us/rest/api/cosmos-db/http-status-codes-for-cosmosdb
func errorTable() wire.Table[azurearm.JSONDataPlaneEntry] {
	shared := azurearm.CosmosErrors()
	entry := func(status int, code string) azurearm.JSONDataPlaneEntry {
		return azurearm.JSONDataPlaneEntry{Status: status, Code: code, Field: shared.Codes[cerrors.Internal].Field}
	}

	return shared.With(wire.Table[azurearm.JSONDataPlaneEntry]{Reasons: wire.Reasons(map[int][]string{
		http.StatusMethodNotAllowed:      {azurearm.ReasonMethodNotAllowed},
		http.StatusRequestEntityTooLarge: {dbdriver.CosmosDocumentTooLarge},
	}, entry)})
}

// writeErr writes err as Cosmos DB answers it.
func writeErr(w http.ResponseWriter, err error) {
	azurearm.WriteJSONDataPlaneCErr(w, errorTable(), err)
}
