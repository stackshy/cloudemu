package driverscan

import (
	"errors"
	"fmt"
	"path/filepath"
)

// MarkerNoIntercept is the //cloudemu:nointercept <reason> marker kind. It
// keeps a context-first Mock method off the interceptor chain.
const MarkerNoIntercept = "nointercept"

// ErrNoInterceptReason is returned for a //cloudemu:nointercept marker
// without a reason.
var ErrNoInterceptReason = errors.New("//cloudemu:nointercept needs a reason")

// LifecycleMethod reports the Mock methods that are lifecycle plumbing, not
// driver calls, so they are never wrapped whatever their signature. Holds and
// Purge are the scope.Member calls of a container delete.
func LifecycleMethod(name string) bool {
	switch name {
	case "Snapshot", "Restore", "Close", "Tick", "Generation", "ReconcileEngines", "Holds", "Purge":
		return true
	default:
		return false
	}
}

// InterceptableMethods returns the exported context-first Mock methods of dir
// that are neither lifecycle plumbing nor marked //cloudemu:nointercept,
// sorted by name: the methods the generated API wraps.
func InterceptableMethods(dir string) ([]Method, error) {
	methods, err := MockMethodsWithSignatures(dir)
	if err != nil {
		return nil, err
	}

	skip, err := NoInterceptMethods(dir)
	if err != nil {
		return nil, err
	}

	var out []Method

	for _, m := range methods {
		if m.CtxFirst && !LifecycleMethod(m.Name) && !skip[m.Name] {
			out = append(out, m)
		}
	}

	return out, nil
}

// NoInterceptMethods returns the Mock methods of dir marked
// //cloudemu:nointercept. The marker must say why.
func NoInterceptMethods(dir string) (map[string]bool, error) {
	markers, err := MethodMarkers(dir)
	if err != nil {
		return nil, err
	}

	out := map[string]bool{}

	for _, mk := range markers {
		if mk.Recv != mockType || mk.Kind != MarkerNoIntercept {
			continue
		}

		if mk.Arg == "" {
			return nil, fmt.Errorf("%s:%d: Mock.%s: %w", filepath.Join(dir, mk.File), mk.Line, mk.Method, ErrNoInterceptReason)
		}

		out[mk.Method] = true
	}

	return out, nil
}
