// archguard:path server/azure/disks/handler.go
package disks

import "strings"

const statuses = "operationStatuses" // want

func isPoll(path string) bool {
	return strings.Contains(path, "/operationresults/") || // want
		strings.Contains(path, "/whatIfOperationResults/") || // want
		strings.Contains(path, "/operations/")
}
