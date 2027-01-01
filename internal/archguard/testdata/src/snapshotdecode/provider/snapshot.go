// archguard:path providers/fixture/svc
package svc

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/fixture/driver"
)

type state struct {
	Items  json.RawMessage             `json:"items,omitempty"`
	Policy map[string][]*driver.Policy `json:"policy,omitempty"`
}

type cleanState struct {
	Clean []driver.Clean `json:"clean"`
	Next  *cleanState    `json:"next,omitempty"`
}

func (m *Mock) Restore(seg snapshot.Segment) error {
	var s state
	if err := json.Unmarshal(seg.State, &s); err != nil { // want
		return err
	}

	c := cleanState{}
	if err := json.Unmarshal(seg.State, &c); err != nil {
		return err
	}

	return seg.Decode(&s)
}
