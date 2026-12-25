// Command clonegen writes clone_gen.go next to every stored type listed in
// types.txt: a Clone method that deep-copies the value. memstore gives a
// writer of a Cloner a private copy (Store.Update, Store.Mutate, Cell), so a
// value a reader holds never changes under it.
//
// Each line of types.txt is <import path>.<Type> for a value method
// `func (x T) Clone() T`, or <import path>.*<Type> for a pointer method
// `func (x *T) Clone() *T` (the form a Store of *T needs). Lines are sorted.
//
// Types are read from compiler export data (go list -export), and the listed
// packages are type-checked from source without their clone_gen.go, so a
// stale generated file never blocks a run. A field of type any must be
// tagged: //clonegen:tree deep-copies it with memstore.CloneTree,
// //clonegen:share keeps the same immutable value. A memstore.Body never
// changes and needs no tag. Channels, funcs, locks and atomics fail
// generation: stored values hold none.
//
// Run it with `go generate ./...` from the repo root.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const (
	modulePath = "github.com/stackshy/cloudemu/v2"
	typesFile  = "internal/clonegen/types.txt"
	outName    = "clone_gen.go"
	filePerm   = 0o600 // git keeps only the executable bit, so tighter is free
)

var errNoModule = errors.New("go.mod of " + modulePath + " not found")

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "clonegen:", err)
		os.Exit(1)
	}
}

func run() error {
	root, err := moduleRoot()
	if err != nil {
		return err
	}

	files, err := generate(context.Background(), root)
	if err != nil {
		return err
	}

	return write(root, files)
}

// moduleRoot walks up from the working directory to the module's go.mod.
func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}

	for {
		b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && strings.Contains(string(b), "module "+modulePath+"\n") {
			return dir, nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errNoModule
		}

		dir = parent
	}
}

// generate renders every clone_gen.go the allowlist asks for, keyed by its
// repo-relative path. A clone_gen.go on disk that the list no longer asks
// for maps to nil.
func generate(ctx context.Context, root string) (map[string][]byte, error) {
	entries, err := readAllowlist(filepath.Join(root, filepath.FromSlash(typesFile)))
	if err != nil {
		return nil, err
	}

	pkgs, err := load(ctx, root, entries)
	if err != nil {
		return nil, err
	}

	out := map[string][]byte{}

	for _, p := range pkgs {
		var src []byte

		if src, err = render(p, entries); err != nil {
			return nil, err
		}

		out[p.relDir+"/"+outName] = src
	}

	existing, err := generatedFiles(root)
	if err != nil {
		return nil, err
	}

	for _, rel := range existing {
		if _, ok := out[rel]; !ok {
			out[rel] = nil
		}
	}

	return out, nil
}

// generatedFiles lists every clone_gen.go of the root module.
func generatedFiles(root string) ([]string, error) {
	var out []string

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		name := d.Name()
		if d.IsDir() {
			if path != root && (name == "testdata" || name == "vendor" || strings.HasPrefix(name, ".") || isModule(path)) {
				return filepath.SkipDir
			}

			return nil
		}

		if name == outName {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}

			out = append(out, filepath.ToSlash(rel))
		}

		return nil
	})

	return out, err
}

func isModule(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "go.mod"))

	return err == nil
}

// write brings the tree in line with files: changed files are written and
// nil entries removed.
func write(root string, files map[string][]byte) error {
	for rel, src := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))

		if src == nil {
			if err := os.Remove(path); err != nil {
				return err
			}

			continue
		}

		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, src) {
			continue
		}

		if err := os.WriteFile(path, src, filePerm); err != nil {
			return err
		}
	}

	return nil
}

// entry is one line of types.txt.
type entry struct {
	pkg     string // import path
	name    string // type name
	pointer bool   // generate func (x *T) Clone() *T
}

func (e entry) key() string { return e.pkg + "." + e.name }

var errAllowlist = errors.New("bad allowlist")

// readAllowlist parses types.txt: sorted, unique, one entry per line.
func readAllowlist(path string) ([]entry, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var (
		out  []entry
		prev string
		seen = map[string]bool{}
	)

	for i, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		dot := strings.LastIndex(line, ".")
		if line == "" || dot <= 0 || strings.ContainsAny(line, " \t") || !strings.HasPrefix(line, modulePath+"/") {
			return nil, fmt.Errorf("%w: %s:%d: want <import path>.<Type> or <import path>.*<Type>, got %q",
				errAllowlist, typesFile, i+1, line)
		}

		e := entry{pkg: line[:dot], name: strings.TrimPrefix(line[dot+1:], "*"), pointer: line[dot+1] == '*'}

		switch {
		case line <= prev:
			return nil, fmt.Errorf("%w: %s:%d: lines must be sorted and unique", errAllowlist, typesFile, i+1)
		case seen[e.key()]:
			return nil, fmt.Errorf("%w: %s:%d: %s is listed twice", errAllowlist, typesFile, i+1, e.key())
		}

		prev, seen[e.key()] = line, true

		out = append(out, e)
	}

	return out, nil
}

// listedPkg is the part of `go list -json` clonegen reads.
type listedPkg struct {
	ImportPath string
	Name       string
	Dir        string
	Export     string
	GoFiles    []string
	DepOnly    bool
}

// pkgInfo is one package that gets a clone_gen.go.
type pkgInfo struct {
	path   string
	name   string
	relDir string
	types  *types.Package
	files  []*ast.File
}

// load type-checks every package the allowlist names. Dependencies come
// from export data; the listed packages themselves are checked from source
// without clone_gen.go, keeping only the declarations (errors in function
// bodies that call a missing Clone are expected and ignored).
func load(ctx context.Context, root string, entries []entry) ([]*pkgInfo, error) {
	var paths []string

	for _, e := range entries {
		if !slices.Contains(paths, e.pkg) {
			paths = append(paths, e.pkg)
		}
	}

	listed, err := goList(ctx, root, paths)
	if err != nil {
		return nil, err
	}

	exports := map[string]string{}
	for _, p := range listed {
		exports[p.ImportPath] = p.Export
	}

	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		if exports[path] == "" {
			return nil, fmt.Errorf("%w: no export data for %s", errAllowlist, path)
		}

		return os.Open(exports[path])
	})

	out := make([]*pkgInfo, 0, len(paths))

	for _, path := range paths {
		p, ok := findListed(listed, path)
		if !ok {
			return nil, fmt.Errorf("%w: package %s not found", errAllowlist, path)
		}

		info, err := check(root, fset, imp, &p)
		if err != nil {
			return nil, err
		}

		out = append(out, info)
	}

	return out, nil
}

func findListed(listed []listedPkg, path string) (listedPkg, bool) {
	for _, p := range listed {
		if p.ImportPath == path && !p.DepOnly {
			return p, true
		}
	}

	return listedPkg{}, false
}

func goList(ctx context.Context, root string, paths []string) ([]listedPkg, error) {
	args := append([]string{"list", "-e", "-export", "-deps", "-json=ImportPath,Name,Dir,Export,GoFiles,DepOnly"}, paths...)

	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	stdout, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w: %s", err, stderr.String())
	}

	var out []listedPkg

	for dec := json.NewDecoder(bytes.NewReader(stdout)); dec.More(); {
		var p listedPkg
		if err := dec.Decode(&p); err != nil {
			return nil, err
		}

		out = append(out, p)
	}

	return out, nil
}

func check(root string, fset *token.FileSet, imp types.Importer, p *listedPkg) (*pkgInfo, error) {
	var files []*ast.File

	for _, name := range p.GoFiles {
		if name == outName {
			continue
		}

		f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.ParseComments)
		if err != nil {
			return nil, err
		}

		files = append(files, f)
	}

	conf := types.Config{Importer: imp, Error: func(error) {}}

	// Body errors are expected (see load); the declarations are complete.
	tpkg, _ := conf.Check(p.ImportPath, fset, files, nil)

	rel, err := filepath.Rel(root, p.Dir)
	if err != nil {
		return nil, err
	}

	return &pkgInfo{path: p.ImportPath, name: p.Name, relDir: filepath.ToSlash(rel), types: tpkg, files: files}, nil
}
