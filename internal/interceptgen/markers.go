package main

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	opdriverPath = driverscan.ModulePath + "/services/operations/driver"

	// opHelperSuffix turns an intercept function into the one that also
	// records an operation: Call1 into Call1Op.
	opHelperSuffix = "Op"

	boolType = "bool"
)

var (
	errOpKind     = errors.New("//cloudemu:operation needs a kind of services/operations/driver/kind.go")
	errOpUnused   = errors.New("//cloudemu:operation on a method the chain does not wrap")
	errOpArity    = errors.New("//cloudemu:operation on a result list with no intercept helper that records")
	errNoDescribe = errors.New("//cloudemu:operation needs a method that describes the operation")
	errPathP      = errors.New("returns the operation itself, which its provider records: remove //cloudemu:operation")
)

// opMethod is a method marked //cloudemu:operation: the codec family of its
// operation and the Mock method that describes it.
type opMethod struct {
	kind     string
	describe driverscan.Method
}

// operation is an opMethod ready to render.
type operation struct {
	kind     string
	helper   string
	describe string
	start    string // the generated file's name for opdriver.Start
}

// operationMethods returns the marked methods of dir by name. A marker that
// would record nothing, or a wrong record, is an error.
func operationMethods(dir string, wrapped []driverscan.Method) (map[string]opMethod, error) {
	list, err := driverscan.OperationMarkers(dir)
	if err != nil {
		return nil, err
	}

	out := map[string]opMethod{}

	for i := range list {
		mk := &list[i]

		om, err := operationMethod(dir, mk, wrapped)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %s.%s: %w", filepath.Join(dir, mk.File), mk.Line, mk.Recv, mk.Method, err)
		}

		out[mk.Method] = om
	}

	return out, nil
}

func operationMethod(dir string, mk *driverscan.Marker, wrapped []driverscan.Method) (opMethod, error) {
	if !slices.Contains(opdriver.Kinds(), mk.Arg) {
		return opMethod{}, fmt.Errorf("%w, not %q", errOpKind, mk.Arg)
	}

	i := slices.IndexFunc(wrapped, func(m driverscan.Method) bool { return m.Name == mk.Method })
	if i < 0 || mk.Recv != "Mock" {
		return opMethod{}, errOpUnused
	}

	if returnsOperation(&wrapped[i]) {
		return opMethod{}, errPathP
	}

	describe, ok, err := driverscan.DescribeMethod(dir, mk.Method)
	if err != nil {
		return opMethod{}, err
	}

	if !ok {
		return opMethod{}, fmt.Errorf("%w: Mock.%s", errNoDescribe, driverscan.DescribeName(mk.Method))
	}

	return opMethod{kind: mk.Arg, describe: describe}, nil
}

// returnsOperation reports whether a result of m holds an opdriver.Operation.
func returnsOperation(m *driverscan.Method) bool {
	for name, path := range m.Imports {
		if path != opdriverPath {
			continue
		}

		for _, r := range m.Results {
			if strings.HasSuffix(r, name+".Operation") {
				return true
			}
		}
	}

	return false
}

// prepareOperation picks the helper of the marked method m and checks that its
// describe method takes the context, m's parameters and its results but the
// error, and returns (opdriver.Start, bool). pm is m prepared.
func prepareOperation(m *driverscan.Method, pm *method, om *opMethod, imports *importSet) (*operation, error) {
	if !slices.Contains(recordingHelpers(), pm.helper+opHelperSuffix) {
		return nil, fmt.Errorf("%s Mock.%s (%s): %w", m.File, m.Name, strings.Join(m.Results, ", "), errOpArity)
	}

	start := imports.add(opdriverPath, "opdriver") + ".Start"

	want := make([]string, 0, len(pm.params)+len(pm.results))

	for _, p := range pm.params {
		if p.variadic {
			p.typ = "[]" + p.typ
		}

		want = append(want, p.typ)
	}

	want = append(want, valueResults(pm)...)

	ok, err := describes(&om.describe, want, start, imports)
	if err != nil {
		return nil, fmt.Errorf("%s Mock.%s: %w", om.describe.File, om.describe.Name, err)
	}

	if !ok {
		return nil, fmt.Errorf("%s: %w: want func (m *Mock) %s(%s) (%s, bool)", om.describe.File, errNoDescribe,
			om.describe.Name, strings.Join(append([]string{"context.Context"}, want...), ", "), start)
	}

	return &operation{kind: om.kind, helper: pm.helper + opHelperSuffix, describe: om.describe.Name, start: start}, nil
}

// recordingHelpers returns the intercept functions that record an operation.
func recordingHelpers() []string {
	return []string{"Call0Op", "CallEOp", "Call1Op", "Call1NOp", "Call2Op"}
}

// valueResults is pm's result list without the error.
func valueResults(pm *method) []string {
	if n := len(pm.results); n > 0 && pm.results[n-1] == errorType {
		return pm.results[:n-1]
	}

	return pm.results
}

// describes reports whether d takes a context and the types in want, and
// returns start and a bool. Types compare as the generated file names them.
func describes(d *driverscan.Method, want []string, start string, imports *importSet) (bool, error) {
	if !d.CtxFirst || len(d.Params) != len(want)+1 || !slices.Equal(d.Results[min(1, len(d.Results)):], []string{boolType}) {
		return false, nil
	}

	got := []string{d.Results[0]}
	for _, p := range d.Params[1:] {
		got = append(got, p.Type)
	}

	for i, typ := range append([]string{start}, want...) {
		if strings.HasPrefix(got[i], "...") {
			return false, nil
		}

		text, err := rewriteType(got[i], d.Imports, imports)
		if err != nil {
			return false, err
		}

		if text != typ {
			return false, nil
		}
	}

	return true, nil
}

// writeDescribe writes the last argument of a recording helper: the call of
// the describe method. call is the argument list of the marked method.
func writeDescribe(b *bytes.Buffer, pm *method, call []string, imports *importSet) {
	args := make([]string, 0, len(call))
	for _, a := range call {
		args = append(args, strings.TrimSuffix(a, "..."))
	}

	sig := "ctx " + imports.byPath[contextPath] + ".Context"

	for i, typ := range valueResults(pm) {
		name := "out"
		for n := i + 1; imports.taken[name] || slices.Contains(args, name); n++ {
			name = "out" + strconv.Itoa(n)
		}

		sig += ", " + name + " " + typ
		args = append(args, name)
	}

	fmt.Fprintf(b, ",\n\t\tfunc(%s) (%s, bool) { return %s.Mock.%s(%s) }", sig, pm.op.start, recv, pm.op.describe,
		strings.Join(args, ", "))
}
