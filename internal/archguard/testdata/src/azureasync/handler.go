// archguard:path server/azure/disks/handler.go
package disks

import "net/http"

const asyncHeader = "Azure-AsyncOperation" // want

func accept(w http.ResponseWriter, url string) {
	w.Header().Set("azure-asyncoperation", url) // want
	w.Header().Set("Operation-Location", url)   // want
	w.Header().Set("Location", url)
}
