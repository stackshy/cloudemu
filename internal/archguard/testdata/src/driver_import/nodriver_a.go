// archguard:path server/aws/nodriver/handler.go
package nodriver

import "net/http"

var _ http.Handler
