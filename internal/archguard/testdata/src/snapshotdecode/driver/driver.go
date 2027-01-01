// archguard:path services/fixture/driver
package driver

import "encoding/json"

type Policy struct {
	Name string
	Raw  json.RawMessage
}

// Clean leaves a nil document out, so nothing is lost.
type Clean struct {
	Raw json.RawMessage `json:",omitempty"`
}
