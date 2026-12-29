package sdkconfig

import (
	"net/http"
	"strings"
)

// kustoIngestPrefix names the ingestion host of a cluster.
const kustoIngestPrefix = "ingest-"

// Kusto returns an HTTP client for the Kusto cluster at clusterHost
// (<cluster>.<region>.kusto.windows.net) and its ingestion host. Requests to
// https://<clusterHost>/... reach the Azure listener at azureListener
// (host:port or URL) and keep clusterHost as the Host header and TLS server
// name. caPEM is the certificate the listener presents.
func Kusto(azureListener, clusterHost string, caPEM []byte) *http.Client {
	host := strings.ToLower(clusterHost)

	return &http.Client{Transport: listenerTransport(azureListener, []string{host, kustoIngestPrefix + host}, caPEM)}
}
