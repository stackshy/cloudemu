// archguard:path internal/snapshot/gate.go
package snapshot

import (
	"context"
	"sync"

	"github.com/stackshy/cloudemu/v2/config" // want
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"golang.org/x/sync/errgroup" // want
)
