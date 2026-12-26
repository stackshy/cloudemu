package containers

import (
	"strings"
	"sync"
)

var dbg sync.Map

func debugAdd(id string) { dbg.Store(strings.ToLower(id), true) }

// DebugHas is temporary.
func DebugHas(id string) bool { _, ok := dbg.Load(strings.ToLower(id)); return ok }
