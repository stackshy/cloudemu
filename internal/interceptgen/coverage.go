package main

import (
	"errors"
	"fmt"
	"go/ast"
	"path/filepath"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
)

var (
	errNoContext   = errors.New("driver methods take no context, so the chain cannot wrap them")
	errNothing     = errors.New("no context-first method for the chain to wrap")
	errStaleMarker = errors.New("the package has context-first methods: remove //cloudemu:nointercept from Mock")
	errUnplaced    = errors.New("factory field holds a mock the generator cannot place")
)

// checkCoverage fails when calls on dir's Mock would miss the chain without
// anyone having said so. wrapped is the number of methods the generated API
// has. The ways out are a context on the driver method, or
// //cloudemu:nointercept <reason> on the method or, for a package with
// nothing to wrap, on the Mock type.
func checkCoverage(dir string, wrapped int) error {
	reason, marked, err := mockReason(dir)
	if err != nil {
		return err
	}

	if marked && wrapped > 0 {
		return fmt.Errorf("%s: %w (%s)", dir, errStaleMarker, reason)
	}

	if marked {
		return nil
	}

	missed, err := unwrappable(dir)
	if err != nil {
		return err
	}

	if len(missed) > 0 {
		return fmt.Errorf("%s: %s: %w; take a context first or mark each //cloudemu:nointercept <reason>",
			dir, strings.Join(missed, ", "), errNoContext)
	}

	if wrapped == 0 {
		return fmt.Errorf("%s: %w; give its operations a context or mark Mock //cloudemu:nointercept <reason>", dir, errNothing)
	}

	return nil
}

// mockReason returns the reason of the //cloudemu:nointercept marker on dir's
// Mock type, which keeps the whole package off the chain.
func mockReason(dir string) (reason string, marked bool, err error) {
	list, err := driverscan.MockMarkers(dir)
	if err != nil {
		return "", false, err
	}

	for _, mk := range list {
		if mk.Kind != driverscan.MarkerNoIntercept {
			continue
		}

		if mk.Arg == "" {
			return "", false, fmt.Errorf("%s:%d: Mock: %w", filepath.Join(dir, mk.File), mk.Line, driverscan.ErrNoInterceptReason)
		}

		return mk.Arg, true, nil
	}

	return "", false, nil
}

// unwrappable lists the driver methods of dir's Mock that take no context and
// carry no marker, as file: Mock.Method.
func unwrappable(dir string) ([]string, error) {
	methods, err := driverscan.NoContextMethods(moduleRoot(dir), dir)
	if err != nil {
		return nil, err
	}

	skip, err := driverscan.NoInterceptMethods(dir)
	if err != nil {
		return nil, err
	}

	var out []string

	for _, m := range methods {
		if !skip[m.Name] && !driverscan.LifecycleMethod(m.Name) {
			out = append(out, m.File+": Mock."+m.Name)
		}
	}

	return out, nil
}

// checkPlaced fails when a factory field of prov holds a mock that gets no
// API because its package is unknown.
func checkPlaced(root, prov string, file *ast.File) error {
	if fields := driverscan.UnplacedMocks(root, file); len(fields) > 0 {
		return fmt.Errorf("providers/%s: Provider.%s: %w; use a mock package under providers/ and set the field from its constructor",
			prov, strings.Join(fields, ", Provider."), errUnplaced)
	}

	return nil
}
