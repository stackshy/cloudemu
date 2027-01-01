// archguard:path server/azure/sample/handler.go
package sample

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

func vaultOf(r *http.Request) string {
	vault, _, _ := strings.Cut(r.Host, ".") // want

	return vault
}

func route() func(*http.Request) bool {
	return func(req *http.Request) bool {
		return strings.HasSuffix(req.Host, ".vault.azure.net") // want
	}
}

func selfLink(r *http.Request) string {
	return "https://" + r.Host + r.URL.Path // want
}

func storage(r *http.Request) bool {
	_, _, ok := azurearm.StorageHost(r.Host)

	return ok && azurearm.IsStorageHost(r.Host) && azurearm.IsServiceHost(r.Host)
}

func copySource(u *url.URL, r *http.Request) string {
	r.Host = "localhost"

	return u.Host
}
