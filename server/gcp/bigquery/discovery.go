package bigquery

import (
	_ "embed"
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// The Discovery document path is the same for every Google API; the version
// tells the BigQuery one apart.
const (
	discoveryPath    = "/$discovery/rest"
	discoveryVersion = "v2"
	servicePath      = "/bigquery/v2/"

	// apiName is the label of the bigquery.googleapis.com host.
	apiName = "bigquery"
)

// discoveryDoc is Google's BigQuery v2 Discovery document, an unchanged copy of
// bigquery/v2/bigquery-api.json in google.golang.org/api v0.291.0.
// Its BSD license is in discovery_v2.LICENSE.
//
//go:embed discovery_v2.json
var discoveryDoc []byte

// isDiscovery reports whether r asks for the BigQuery v2 Discovery document. A
// request addressed to another API by host name or path alias is not BigQuery's.
func isDiscovery(r *http.Request) bool {
	if r.Method != http.MethodGet || r.URL.Path != discoveryPath || r.URL.Query().Get("version") != discoveryVersion {
		return false
	}

	api := sharedpath.Named(r)

	return api == "" || api == apiName
}

// serveDiscovery answers with the Discovery document. Its URLs name this
// server, because a client sends its calls to the URLs the document gives.
func serveDiscovery(w http.ResponseWriter, r *http.Request) {
	var doc map[string]any
	if err := json.Unmarshal(discoveryDoc, &doc); err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, err.Error()))
		return
	}

	host := reqHost(r)
	doc["rootUrl"] = host + "/"
	doc["mtlsRootUrl"] = host + "/"
	doc["baseUrl"] = host + servicePath

	// A client with a matching location uses its regional URL before rootUrl.
	endpoints, _ := doc["endpoints"].([]any)
	for _, item := range endpoints {
		if endpoint, ok := item.(map[string]any); ok {
			endpoint["endpointUrl"] = host + "/"
		}
	}

	gcprest.WriteJSON(w, http.StatusOK, doc)
}
