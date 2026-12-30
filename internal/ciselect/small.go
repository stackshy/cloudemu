package main

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// maxServices is how many services a small change may touch.
const maxServices = 3

// slowReaders are readers a small change leaves to the full run: they start
// serve or write the generated pages, which the Checks job does too.
func slowReaders() []string { return []string{serveDir, coverage, harness} }

// guardLists are the lists of the guards, such as the golden file of the driver
// interfaces, which most changes of a service extend. Only the guards and a test
// of persist read them, and a small change runs both.
const guardLists = guards + "/testdata"

// narrow cuts the plan down to the services of a small change: every code file
// belongs to the packages of at most maxServices services, and nothing else of
// the repository is built on them but the provider, the server and the handlers
// that name them. In doubt the plan stays as it is.
func (p *plan) narrow(changes []change, graphs []*graph, s *services) {
	if p.Why != "" || p.Text || !p.Code {
		return
	}

	of, dirs, why := s.touched(changes, graphs)
	if len(of) == 0 {
		p.Shared = why

		return
	}

	head := graphs[len(graphs)-1]

	p.Small = of
	p.Tests = s.testsOf(p.Tests, of, dirs, graphs)
	p.Compile = p.Compile && slices.ContainsFunc(dirs, s.named)
	p.Clouds = nil

	for _, name := range of {
		cloud, _, _ := strings.Cut(name, "/")
		p.Clouds = append(p.Clouds, cloud)
	}

	p.Clouds = sorted(p.Clouds)
	p.Legs = smallLegs(p.Clouds)
	p.SkipRows = s.otherStates(of)

	// The tests of the compat page are fast, and a service with a cell can break them.
	if s.hasCell(of, head) {
		for _, c := range p.Clouds {
			if dir := compatDir + "/" + c; head.tests[dir] != nil {
				p.Tests = append(p.Tests, dir)
			}
		}

		p.Tests = sorted(p.Tests)
	}
}

// named reports whether a contrib module can name a symbol of a package. Every
// service is somewhere below what the modules import, so that alone says nothing.
func (s *services) named(dir string) bool { return under(dir, "services") || s.contrib[dir] }

// touched returns the services of a small change and the packages it changes,
// or why it is shared.
func (s *services) touched(changes []change, graphs []*graph) (of, dirs []string, why string) {
	for _, c := range changes {
		if c.reading() || c.alwaysChecked() || under(c.file, guardLists) {
			continue
		}

		placed := false

		for _, g := range graphs {
			dir, ok := g.owner(c.file)
			if !ok {
				continue
			}

			names, ok := s.reached(dir, ownTest(c.file), g)
			if !ok {
				return nil, nil, dir + " is more than one service"
			}

			placed = true

			of = append(of, names...)
			dirs = append(dirs, dir)
		}

		if !placed {
			return nil, nil, c.file + " belongs to no service"
		}
	}

	if of = sorted(of); len(of) > maxServices {
		return nil, nil, fmt.Sprintf("%d services are more than %d", len(of), maxServices)
	}

	return of, sorted(dirs), ""
}

// reached returns the services a package belongs to: its own, and those whose
// code names it in an import. It is false for a package of a provider or a
// server that anything else is built on, and for one outside the directories of
// the services. The driver interface of a service is also named by what wraps
// every service, such as features/chaos, whose tests run as those of an importer.
func (s *services) reached(dir string, onlyTest bool, g *graph) ([]string, bool) {
	var out []string

	own := s.service(serviceOf(dir))

	switch {
	case own != "":
		out = append(out, own)
	case !strings.HasPrefix(dir, "services/"):
		return nil, false
	}

	if onlyTest && own != "" {
		return out, true
	}

	for by := range g.importers[dir] {
		of := s.service(serviceOf(by))

		switch {
		case of != "":
			out = append(out, of)
		case own != "" && !registers(by):
			return nil, false
		}
	}

	return out, len(out) > 0
}

// registers reports the packages that name every service of a cloud.
func registers(dir string) bool {
	return slices.ContainsFunc([]string{aws, azure, gcp, oci}, func(c string) bool { return dir == "providers/"+c || dir == "server/"+c })
}

// testsOf are the tests of a small change: the changed packages, those that
// import them, every package of the services, and the readers that take little.
func (s *services) testsOf(selected, of, dirs []string, graphs []*graph) []string {
	return slices.DeleteFunc(slices.Clone(selected), func(t string) bool {
		if slices.Contains(dirs, t) || slices.Contains(of, s.service(serviceOf(t))) {
			return false
		}

		if slices.Contains(readers(), t) && !slices.Contains(slowReaders(), t) {
			c := cloudOf(t)

			return c != "" && !slices.ContainsFunc(of, func(name string) bool { return strings.HasPrefix(name, c+"/") })
		}

		return !slices.ContainsFunc(graphs, func(g *graph) bool {
			return slices.ContainsFunc(dirs, func(d string) bool { return g.importers[d][t] || g.testers[d][t] })
		})
	})
}

// hasCell reports whether the compat page has a cell of a service.
func (s *services) hasCell(of []string, head *graph) bool {
	for service := range s.compat {
		for dir := range head.importers["services/"+service+"/driver"] {
			if slices.Contains(of, s.service(serviceOf(dir))) {
				return true
			}
		}
	}

	return false
}

// smallLegs are the Real-user legs with the rows of the clouds.
func smallLegs(clouds []string) []string {
	var out []string

	for _, c := range clouds {
		switch c {
		case aws:
			out = append(out, string(servetest.LegAWS), string(servetest.LegAWSState))
		case azure:
			out = append(out, string(servetest.LegAzure))
		case gcp:
			out = append(out, string(servetest.LegGCP))
		default:
			out = append(out, string(servetest.LegOther))
		}
	}

	return sorted(out)
}

// otherStates is the -skip pattern of the state rows of other services. A row
// whose service is not known runs.
func (s *services) otherStates(of []string) string {
	names := map[string][]string{}

	for _, row := range slices.Sorted(maps.Keys(s.states)) {
		if service := s.states[row]; service != "" && !slices.Contains(of, service) {
			cloud, name, _ := strings.Cut(row, "/")
			names[cloud] = append(names[cloud], regexp.QuoteMeta(name))
		}
	}

	out := make([]string, 0, len(names)+1)
	out = append(out, "^"+stateGuard+"$")

	for _, cloud := range slices.Sorted(maps.Keys(names)) {
		out = append(out, fmt.Sprintf("^%s$/.*/^%s$/^(%s)$", stateTest, cloud, strings.Join(names[cloud], "|")))
	}

	return strings.Join(out, "|")
}

// fixturesOnly cuts the Terraform job down to the rows of the changed fixtures,
// when nothing else of its module changed. A directory without a row of
// TestTerraformLifecycle belongs to another test, and every leg runs.
func (p *plan) fixturesOnly(changes []change, s *services) {
	var dirs []string

	for _, c := range changes {
		rest, ok := strings.CutPrefix(c.file, "contrib/"+terraform+"/")
		if !ok {
			if under(c.file, harness) {
				return
			}

			continue
		}

		name, ok := strings.CutPrefix(rest, "fixtures/")
		dir, _, _ := strings.Cut(name, "/")

		if !ok || !slices.ContainsFunc(s.fixtures, func(x fixture) bool { return x.dir() == dir }) {
			return
		}

		dirs = append(dirs, dir)
	}

	if p.Why == "" && len(dirs) > 0 {
		p.Terraform, p.SkipFixtures = s.terraform(dirs)
	}
}

// terraform returns the legs of the fixtures in dirs, and the -skip pattern of
// the other fixtures.
func (s *services) terraform(dirs []string) (legs []string, skip string) {
	var others []string

	for _, x := range s.fixtures {
		switch {
		case !slices.Contains(dirs, x.dir()):
			others = append(others, regexp.QuoteMeta(x.name))
		case x.leg != aws:
			legs = append(legs, x.leg)
		default:
			legs = append(legs, "aws-serve")

			if x.both {
				legs = append(legs, "aws-inprocess")
			}
		}
	}

	return sorted(legs), "^" + lifecycleTest + "$/^(" + strings.Join(others, "|") + ")$"
}
