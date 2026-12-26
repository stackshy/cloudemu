package eventgrid

import (
	"net/http"
	"strings"

	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	rmProvider        = "Microsoft.Resources"
	verbWrite         = "write"
	verbDelete        = "delete"
	verbAction        = "action"
	segResourceGroups = "resourceGroups"
)

// parseARMWrite derives the resource and operation of an ARM write from its
// method and path. A POST is an action on the resource named before its last
// segment. It reports false for a path outside a subscription.
func parseARMWrite(method, path string) (ebdriver.ResourceOperation, bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 || !strings.EqualFold(parts[0], segSubscriptions) || parts[1] == "" {
		return ebdriver.ResourceOperation{}, false
	}

	op, verb := ebdriver.ResourceOperation{Subscription: parts[1]}, verbWrite

	switch method {
	case http.MethodDelete:
		verb = verbDelete
	case http.MethodPost:
		verb = parts[len(parts)-1] + "/" + verbAction
		parts = parts[:len(parts)-1]
	}

	if len(parts) >= 4 && strings.EqualFold(parts[2], segResourceGroups) {
		op.ResourceGroup = parts[3]
	}

	op.ResourceURI = "/" + strings.Join(parts, "/")

	ok := setOperation(&op, parts, verb)

	return op, ok
}

// setOperation fills the provider and name of op from the resource path parts (the
// segments of the resource URI) and reports whether they name a resource.
func setOperation(op *ebdriver.ResourceOperation, parts []string, verb string) bool {
	last := lastProvidersIndex(parts)
	if last < 0 {
		op.Provider = rmProvider
		op.Name = rmProvider + "/subscriptions/" + segResourceGroups + "/" + verb

		return op.ResourceGroup != "" && len(parts) == 4
	}

	op.Provider = parts[last+1]

	types := make([]string, 0, len(parts))
	for i := last + 2; i < len(parts); i += 2 {
		types = append(types, parts[i])
	}

	op.Name = op.Provider + "/" + strings.Join(types, "/") + "/" + verb

	return len(types) > 0
}

// lastProvidersIndex returns the index of the last "providers" segment that
// is followed by a namespace, or -1.
func lastProvidersIndex(parts []string) int {
	for i := len(parts) - 2; i >= 2; i-- {
		if parts[i] == segProviders {
			return i
		}
	}

	return -1
}

// ObserveResourceWrite raises the Resource Manager event of a successful ARM
// write. The provider delivers it in the background.
func (h *Handler) ObserveResourceWrite(r *http.Request) {
	op, ok := parseARMWrite(r.Method, r.URL.Path)
	if !ok || h.grid == nil {
		return
	}

	op.CorrelationID = r.Header.Get("X-Ms-Correlation-Request-Id")
	op.HTTP = ebdriver.ResourceOperationRequest{
		ClientRequestID: r.Header.Get("X-Ms-Client-Request-Id"),
		ClientIPAddress: clientIP(r),
		Method:          r.Method,
		URL:             r.URL.String(),
	}

	_ = h.grid.PublishResourceEvents(withDeliveryDepth(r), &op)
}

func clientIP(r *http.Request) string {
	host := r.RemoteAddr
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}

	return host
}
