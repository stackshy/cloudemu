// archguard:path server/wire/example/example.go
package errorwriter

import "net/http"

func WriteError(w http.ResponseWriter, status int, code string) { // want
	writeError(w, status, code)
}

func WriteCErr(w http.ResponseWriter, err error) { writeError(w, 500, err.Error()) }

func WriteBody(w http.ResponseWriter, status int, body any) {}

func writeError(w http.ResponseWriter, status int, code string) {}
