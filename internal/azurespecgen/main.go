// Command azurespecgen writes providers/azure/rpregistration/api_versions.json:
// the resource types of every Azure resource provider and the api-versions of
// each, read from the Resource Manager specifications Azure publishes.
//
// It needs a checkout of https://github.com/Azure/azure-rest-api-specs, so it
// is run by hand and not by go generate:
//
//	go run ./internal/azurespecgen -specs <checkout>
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	defaultOut = "providers/azure/rpregistration/api_versions.json"
	outMode    = 0o600

	resourcesNamespace = "Microsoft.Resources"
	providersSegment   = "providers"
)

var errNoSpecs = errors.New("no Resource Manager specification found")

var (
	// reSpec matches the path of a specification file: its namespace and its
	// api-version.
	reSpec = regexp.MustCompile(`/resource-manager/([^/]+)/(?:.*/)?(?:stable|preview)/(\d{4}-\d{2}-\d{2}(?:-[a-zA-Z]+)?)/`)

	reVersionList = regexp.MustCompile(`\[[^\]]*\]`)
)

func main() {
	specs := flag.String("specs", "", "checkout of azure-rest-api-specs")
	out := flag.String("out", defaultOut, "file to write")

	flag.Parse()

	if err := run(*specs, *out); err != nil {
		fmt.Fprintln(os.Stderr, "azurespecgen:", err)
		os.Exit(1)
	}
}

func run(specs, out string) error {
	c := catalog{}

	if err := c.addTree(filepath.Join(specs, "specification")); err != nil {
		return err
	}

	if len(c) == 0 {
		return fmt.Errorf("%w in %q", errNoSpecs, specs)
	}

	body, err := json.MarshalIndent(c.versions(), "", "  ")
	if err != nil {
		return err
	}

	// One type per line, so an update of the file shows what changed.
	body = append(reVersionList.ReplaceAllFunc(body, func(list []byte) []byte {
		return bytes.Join(bytes.Fields(list), nil)
	}), '\n')

	return os.WriteFile(out, body, outMode)
}

// catalog holds the resource types of each namespace, both by lower-case name.
type catalog map[string]*namespace

type namespace struct {
	name  string
	types map[string]*resourceType
}

type resourceType struct {
	name     string // as the newest version writes it
	newest   string
	versions map[string]bool
}

func (c catalog) addTree(root string) error {
	files := os.DirFS(root)

	return fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			if d.Name() == "examples" {
				return fs.SkipDir
			}

			return nil
		}

		spec := reSpec.FindStringSubmatch(path)
		if spec == nil || filepath.Ext(path) != ".json" {
			return nil
		}

		body, err := fs.ReadFile(files, path)
		if err != nil {
			return err
		}

		if err := c.addSpec(spec[1], spec[2], body); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}

		return nil
	})
}

// addSpec adds the resource types of one specification file. A file of shared
// definitions has no paths. A path that names no provider counts only in a file
// of the Resource Manager: others write an action on a group that way.
func (c catalog) addSpec(owner, version string, body []byte) error {
	var spec struct {
		Paths  map[string]map[string]json.RawMessage `json:"paths"`
		MSPath map[string]map[string]json.RawMessage `json:"x-ms-paths"`
	}

	if err := json.Unmarshal(bytes.TrimPrefix(body, []byte("\ufeff")), &spec); err != nil {
		return err
	}

	for _, paths := range []map[string]map[string]json.RawMessage{spec.Paths, spec.MSPath} {
		for _, path := range slices.Sorted(maps.Keys(paths)) {
			if owner == resourcesNamespace || strings.Contains(strings.ToLower(path), "/"+providersSegment+"/") {
				c.addPath(owner, version, path, paths[path])
			}
		}
	}

	return nil
}

func (c catalog) addPath(owner, version, path string, methods map[string]json.RawMessage) {
	path, _, _ = strings.Cut(path, "?") // x-ms-paths tells operations apart by query

	name, segs := splitPath(path)
	if strings.EqualFold(name, owner) {
		name = owner // some files write it in lower case
	}

	// A POST on a word after a name is an action of the resource, not a type.
	delete(methods, "parameters") // shared by the methods of the path

	if _, post := methods["post"]; post && len(methods) == 1 && len(segs)%2 == 1 && len(segs) > 1 {
		segs = segs[:len(segs)-1]
	}

	typ := ""

	for i := 0; i < len(segs); i += 2 {
		if strings.Contains(segs[i], "{") {
			return
		}

		typ = strings.TrimPrefix(typ+"/"+segs[i], "/")
		c.add(name, typ, version)
	}
}

func (c catalog) add(name, typ, version string) {
	ns := c[strings.ToLower(name)]
	if ns == nil {
		ns = &namespace{name: name, types: map[string]*resourceType{}}
		c[strings.ToLower(name)] = ns
	}

	rt := ns.types[strings.ToLower(typ)]
	if rt == nil {
		rt = &resourceType{versions: map[string]bool{}}
		ns.types[strings.ToLower(typ)] = rt
	}

	if version > rt.newest {
		rt.name, rt.newest = typ, version
	}

	rt.versions[version] = true
}

// versions returns the catalog the way the file holds it.
func (c catalog) versions() map[string]map[string][]string {
	out := make(map[string]map[string][]string, len(c))

	for _, ns := range c {
		types := make(map[string][]string, len(ns.types))
		for _, rt := range ns.types {
			types[rt.name] = slices.Sorted(maps.Keys(rt.versions))
		}

		out[ns.name] = types
	}

	return out
}

// splitPath returns the namespace a path belongs to and the type and name
// segments after it. The Resource Manager's own paths name no provider.
func splitPath(path string) (name string, segs []string) {
	parts := strings.Split(strings.Trim(path, "/"), "/")

	for i := len(parts) - 1; i >= 0; i-- {
		if !strings.EqualFold(parts[i], providersSegment) || i+1 >= len(parts) || strings.Contains(parts[i+1], "{") {
			continue
		}

		return parts[i+1], parts[i+2:]
	}

	// subscriptions/{id}/resourceGroups/{name}/... and .../providers/{namespace}/register
	if len(parts) > 2 && strings.EqualFold(parts[0], "subscriptions") {
		switch {
		case strings.EqualFold(parts[2], "resourcegroups"):
			return resourcesNamespace, []string{"resourceGroups"}
		case strings.EqualFold(parts[2], providersSegment):
			return resourcesNamespace, []string{providersSegment}
		}
	}

	return resourcesNamespace, parts
}
