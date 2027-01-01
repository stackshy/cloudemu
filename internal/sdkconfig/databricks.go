package sdkconfig

import (
	"strings"

	"github.com/databricks/databricks-sdk-go"
	dbxconfig "github.com/databricks/databricks-sdk-go/config"
)

// Databricks returns a databricks-sdk-go config for the workspace at
// workspaceHost (adb-<id>.<n>.azuredatabricks.net) that reaches the Azure
// listener at azureListener (host:port or URL) while keeping workspaceHost as
// the Host header and TLS server name. caPEM is the certificate the listener
// presents. The token is sent as a personal access token.
func Databricks(azureListener, workspaceHost, token string, caPEM []byte) *databricks.Config {
	host := strings.ToLower(workspaceHost)

	return &databricks.Config{
		Host:          "https://" + host,
		Token:         token,
		Credentials:   dbxconfig.PatCredentials{},
		HTTPTransport: listenerTransport(azureListener, []string{host}, caPEM),
	}
}
