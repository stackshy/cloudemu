package azure

import (
	"net/http"
	"os"

	"github.com/stackshy/cloudemu/v2/internal/containers"
)

func debugEvict(r *http.Request, ok bool) {
	id := deletedIDFromPath(r.URL.Path)
	if r.Method != http.MethodDelete || !ok || id == "" || containers.DebugHas(id) {
		return
	}
	f, _ := os.OpenFile(os.Getenv("DBG_EVICT"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	_, _ = f.WriteString("NOREPORT " + id + "\n")
	_ = f.Close()
}
