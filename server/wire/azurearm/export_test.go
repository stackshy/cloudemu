package azurearm

import "net/http"

// WriteStorageXMLError exposes writeStorageXMLError to the golden test, which is
// an external test because package server imports this one.
func WriteStorageXMLError(w http.ResponseWriter, status int, code, message string) {
	writeStorageXMLError(w, status, code, message)
}
