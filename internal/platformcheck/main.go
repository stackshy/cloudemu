// Command platformcheck type-checks a command and everything it imports for
// other platforms, without compiling it:
//
//	go run ./internal/platformcheck ./cmd/cloudemu linux/arm64 windows/amd64
//
// A change that breaks one platform (a syscall Windows does not have, a file
// left out by a build tag) fails here in seconds; compiling the CLI for a
// platform takes minutes. The Release builds job runs it on a pull request and
// compiles every platform on development and before a release.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const minArgs = 3 // the program, the package and one platform

var (
	errUsage     = errors.New("usage: platformcheck <package> <goos/goarch>, one or more platforms")
	errTypeCheck = errors.New("does not type-check")
	errNoImport  = errors.New("not among the listed packages")
)

func main() {
	if err := run(context.Background(), os.Args, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "platformcheck:", err)
		os.Exit(1)
	}
}

// run checks every platform, also after one failed, so one run shows them all.
func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) < minArgs {
		return errUsage
	}

	var errs []error

	for _, platform := range args[2:] {
		n, err := checkPlatform(ctx, ".", args[1], platform)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", platform, err))

			continue
		}

		fmt.Fprintf(out, "%s: %d packages type-check\n", platform, n)
	}

	return errors.Join(errs...)
}

// listed is the part of a go list package this command reads.
type listed struct {
	ImportPath string
	Dir        string
	Standard   bool
	GoFiles    []string
	ImportMap  map[string]string
	Module     *struct{ GoVersion string }
}

// checkPlatform type-checks pkg and its dependencies, found from dir, and
// returns how many packages that are.
func checkPlatform(ctx context.Context, dir, pkg, platform string) (int, error) {
	goos, goarch, ok := strings.Cut(platform, "/")
	sizes := types.SizesFor("gc", goarch)

	if !ok || sizes == nil {
		return 0, errUsage
	}

	pkgs, err := list(ctx, dir, pkg, goos, goarch)
	if err != nil {
		return 0, err
	}

	var errs []error

	fset := token.NewFileSet()
	checked := map[string]*types.Package{"unsafe": types.Unsafe}

	for i := range pkgs {
		p := &pkgs[i]
		if checked[p.ImportPath] != nil {
			continue
		}

		if checked[p.ImportPath], err = check(fset, sizes, p, checked); err != nil {
			errs = append(errs, fmt.Errorf("%s %w: %w", p.ImportPath, errTypeCheck, err))
		}
	}

	return len(pkgs), errors.Join(errs...)
}

// list returns pkg and its dependencies for a platform, each after the ones it
// imports, without cgo as a release builds. go list fails on a missing package,
// file or embed pattern.
func list(ctx context.Context, dir, pkg, goos, goarch string) ([]listed, error) {
	const fields = "-json=ImportPath,Dir,Standard,GoFiles,ImportMap,Module"

	var stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, "go", "list", "-deps", fields, "--", pkg) //nolint:gosec // the package the CI job names
	cmd.Dir = dir
	cmd.Stderr = &stderr
	cmd.Env = append(cmd.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)

	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w: %s", err, stderr.String())
	}

	var pkgs []listed

	for dec := json.NewDecoder(bytes.NewReader(out)); dec.More(); {
		var p listed
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("go list: %w", err)
		}

		pkgs = append(pkgs, p)
	}

	return pkgs, nil
}

// check type-checks one package against the ones it imports.
func check(fset *token.FileSet, sizes types.Sizes, p *listed, checked map[string]*types.Package) (*types.Package, error) {
	files := make([]*ast.File, 0, len(p.GoFiles))

	for _, name := range p.GoFiles {
		// Comments hold the go:build line that sets a file's language version.
		f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}

		files = append(files, f)
	}

	conf := types.Config{
		Importer: importer{importMap: p.ImportMap, checked: checked},
		Sizes:    sizes,
		// The toolchain's own tests cover the bodies of the standard library.
		IgnoreFuncBodies: p.Standard,
	}
	if p.Module != nil && p.Module.GoVersion != "" {
		conf.GoVersion = "go" + p.Module.GoVersion
	}

	return conf.Check(p.ImportPath, fset, files, nil)
}

// importer resolves the imports of one package among the checked ones.
type importer struct {
	importMap map[string]string
	checked   map[string]*types.Package
}

func (i importer) Import(path string) (*types.Package, error) {
	if mapped := i.importMap[path]; mapped != "" {
		path = mapped
	}

	if pkg := i.checked[path]; pkg != nil {
		return pkg, nil
	}

	return nil, fmt.Errorf("%s: %w", path, errNoImport)
}
