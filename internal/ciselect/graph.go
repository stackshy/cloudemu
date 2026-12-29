package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// graph is the import graph of one module at one commit. Packages are named by
// their directory in the repository ("." is its root).
type graph struct {
	// packages holds every directory with a package of the module.
	packages map[string]bool
	// tests maps a package with tests to every directory of the repository its
	// test binary is built from, its own included.
	tests map[string]map[string]bool
	// users maps a directory to the packages whose code, not tests, is built
	// from it, itself included.
	users map[string]map[string]bool
	// importers maps a directory to the packages whose code names it in an
	// import, testers to those whose tests do.
	importers, testers map[string]map[string]bool
}

// listed is the part of a go list package this command reads.
type listed struct {
	ImportPath string
	Dir        string
	ForTest    string
	Standard   bool
	Deps       []string
	Imports    []string
	// The imports of the tests of the package, in it and beside it.
	TestImports, XTestImports []string
	Error                     *struct{ Err string }
	DepsErrors                []*struct{ Err string }
}

var errGoList = errors.New("go list cannot load the module")

// loadGraph lists the module in root/module with its tests. An error of any
// package is an error: a graph with a hole would leave tests out.
func loadGraph(ctx context.Context, root, module string) (*graph, error) {
	const fields = "-json=ImportPath,Dir,ForTest,Standard,Deps,Imports,TestImports,XTestImports,Error,DepsErrors"

	var stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, "go", "list", "-e", "-deps", "-test", fields, "./...")
	cmd.Dir = filepath.Join(root, module)
	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w %s: %w: %s", errGoList, cmd.Dir, err, stderr.String())
	}

	return parseGraph(out, root, module)
}

// parseGraph builds the graph from the output of go list.
func parseGraph(out []byte, root, module string) (*graph, error) {
	pkgs, dirs, err := parseList(out, root)
	if err != nil {
		return nil, err
	}

	g := &graph{
		packages: map[string]bool{}, tests: map[string]map[string]bool{}, users: map[string]map[string]bool{},
		importers: map[string]map[string]bool{}, testers: map[string]map[string]bool{},
	}

	for i := range pkgs {
		g.add(&pkgs[i], dirs, module)
	}

	if len(g.packages) == 0 {
		return nil, fmt.Errorf("%w: no package in %s", errGoList, path.Join(root, module))
	}

	return g, nil
}

// parseList returns the packages of the repository and the directory of each.
func parseList(out []byte, root string) ([]listed, map[string]string, error) {
	var pkgs []listed

	dirs := map[string]string{}

	for dec := json.NewDecoder(bytes.NewReader(out)); dec.More(); {
		var p listed
		if err := dec.Decode(&p); err != nil {
			return nil, nil, fmt.Errorf("%w: %w", errGoList, err)
		}

		if p.Error != nil || len(p.DepsErrors) > 0 {
			return nil, nil, fmt.Errorf("%w: package %s has errors", errGoList, p.ImportPath)
		}

		if dir, ok := within(root, p.Dir); ok && !p.Standard {
			dirs[p.ImportPath] = dir

			pkgs = append(pkgs, p)
		}
	}

	return pkgs, dirs, nil
}

// add adds one package or test binary of go list.
func (g *graph) add(p *listed, dirs map[string]string, module string) {
	dir := dirs[p.ImportPath]
	own := under(dir, module)

	if own {
		g.packages[dir] = true
	}

	if strings.HasSuffix(p.ImportPath, ".test") {
		if own {
			g.tests[dir] = closure(p, dir, dirs)
		}

		return
	}

	if p.ForTest != "" {
		return
	}

	for d := range closure(p, dir, dirs) {
		link(g.users, d, dir)
	}

	for _, i := range p.Imports {
		link(g.importers, dirs[i], dir)
	}

	for _, i := range slices.Concat(p.TestImports, p.XTestImports) {
		link(g.testers, dirs[i], dir)
	}
}

// link records that the package by names the directory dir.
func link(m map[string]map[string]bool, dir, by string) {
	if m[dir] == nil {
		m[dir] = map[string]bool{}
	}

	m[dir][by] = true
}

// closure returns the repository directories p is built from.
func closure(p *listed, dir string, dirs map[string]string) map[string]bool {
	out := map[string]bool{dir: true}

	for _, d := range p.Deps {
		if on, ok := dirs[d]; ok {
			out[on] = true
		}
	}

	return out
}

// within returns dir as a slash path below root.
func within(root, dir string) (string, bool) {
	rel, err := filepath.Rel(root, dir)
	if err != nil || dir == "" {
		return "", false
	}

	rel = filepath.ToSlash(rel)

	return rel, rel != ".." && !strings.HasPrefix(rel, "../")
}

// under reports whether the slash path p is dir or below it.
func under(p, dir string) bool {
	return dir == "" || dir == "." || p == dir || strings.HasPrefix(p, dir+"/")
}

// owner returns the package a file belongs to: the nearest directory above it
// that holds one. A file of the repository root belongs to none, because
// anything may read it.
func (g *graph) owner(file string) (string, bool) {
	for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
		if g.packages[dir] {
			return dir, true
		}
	}

	return "", false
}
