package svc

import "encoding/json"

// parse reads a request, not a snapshot.
func parse(b []byte) error {
	var s state

	return json.Unmarshal(b, &s)
}
