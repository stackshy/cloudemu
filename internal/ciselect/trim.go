package main

import (
	"cmp"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// trim cuts the plan of a pull request down to the change itself, so that the
// answer comes in minutes: the tests of the changed packages and services, one
// leg of each changed cloud and the changed contrib modules. What else the change
// can break runs twice a day on development and before a release.
func (p *plan) trim(changes []change, graphs []*graph, s *services) {
	if !p.Code && len(p.Contrib) == 0 {
		return
	}

	rows := rowLegs(changes)

	p.Contrib = slices.DeleteFunc(p.Contrib, func(m string) bool {
		return !rows["contrib-"+m] && !rows[m] && !slices.ContainsFunc(changes, func(c change) bool { return under(c.file, "contrib/"+m) })
	})
	p.Terraform = p.trimTerraform(rows)
	p.ImageLegs = trimImages(p.ImageLegs, rows, dockerLines(changes))

	if len(p.Small) > 0 {
		return
	}

	of, dirs := s.changedIn(changes, graphs)
	all := p.Tests

	// The importers too, unless they are half the repository.
	if p.Tests = s.testsOf(all, of, dirs, graphs); len(p.Tests) > shardPackages {
		p.Tests = s.testsOf(all, of, dirs, nil)
	}

	if len(p.Legs) > 0 {
		p.Legs = trimLegs(p.Legs, dirs, rows)
	}
}

// changedIn returns the services and the packages the files belong to.
func (s *services) changedIn(changes []change, graphs []*graph) (of, dirs []string) {
	for _, c := range changes {
		for _, g := range graphs {
			dir, ok := g.owner(c.file)
			if !ok {
				continue
			}

			dirs = append(dirs, dir)

			if name := s.service(serviceOf(dir)); name != "" {
				of = append(of, name)
			}
		}
	}

	return sorted(of), sorted(dirs)
}

// trimLegs keeps the leg of each cloud with a changed package and those with a
// changed list of rows. A change of shared code has none of them and runs one leg.
func trimLegs(legs, dirs []string, rows map[string]bool) []string {
	out := slices.DeleteFunc(slices.Clone(legs), func(l string) bool {
		changed := slices.ContainsFunc(dirs, func(d string) bool { c := cloudOf(d); return c != "" && cloudLeg(c) == l })

		return !changed && !rows["realuser-binary/"+l]
	})
	if len(out) == 0 {
		return []string{string(servetest.LegAWS)}
	}

	return out
}

// trimImages keeps the legs with a changed list of rows on the images, and the one
// that runs the documented docker run commands when these changed.
func trimImages(legs []string, rows map[string]bool, docker bool) []string {
	return slices.DeleteFunc(legs, func(l string) bool {
		return !rows["realuser-image/"+l] && !rows["realuser-terraform/"+l] && (!docker || l != string(servetest.LegOther))
	})
}

// trimTerraform is every leg with a changed list of rows, the legs of the changed
// fixtures, which fixturesOnly picks later, and else one leg.
func (p *plan) trimTerraform(rows map[string]bool) []string {
	if !slices.Contains(p.Contrib, terraform) {
		return nil
	}

	legs := slices.DeleteFunc(terraformLegs(), func(l string) bool {
		return !slices.ContainsFunc(slices.Collect(maps.Keys(rows)), func(r string) bool {
			name, ok := strings.CutPrefix(r, terraform+"/")

			return ok && strings.HasPrefix(l, name)
		})
	})
	if len(legs) == 0 {
		legs = []string{awsServeLeg}
	}

	return legs
}

// dockerLines reports a change of the documented docker run commands, which the
// other leg runs on the images.
func dockerLines(changes []change) bool {
	return slices.ContainsFunc(changes, func(c change) bool { return c.docker || c.file == servetest.DockerCommandsFile })
}

// cloudLeg is the Real-user leg with the rows of a cloud. Its state rows, a leg of
// their own for AWS, are left to the full run.
func cloudLeg(cloud string) string {
	switch cloud {
	case aws, azure, gcp:
		return cloud
	}

	return string(servetest.LegOther)
}

// rowLegs are the changed lists of rows, as <step>/<leg>, and the step alone.
func rowLegs(changes []change) map[string]bool {
	out := map[string]bool{}

	for _, c := range changes {
		if list, ok := strings.CutPrefix(c.file, harness+"/runcheck/rows/"); ok {
			step, _, _ := strings.Cut(list, "/")
			out[strings.TrimSuffix(list, ".txt")], out[step] = true, true
		}
	}

	return out
}

// special adds what a pull request runs for a file that can break any job
// (everything): the package it is in, one leg on the binary, for a module file the
// compile of every contrib module, and for a Dockerfile one leg on the images.
func (p *plan) special(files []change, graphs []*graph) {
	if len(files) == 0 {
		return
	}

	p.Code, p.Text = true, false
	p.Shared = cmp.Or(p.Shared, files[0].file+" can change any job")
	_, dirs := (&services{}).changedIn(files, graphs)
	p.Tests = append(append(p.Tests, guards), dirs...)

	if len(p.Legs) == 0 {
		p.Legs = []string{string(servetest.LegAWS)}
	}

	for _, c := range files {
		switch name := path.Base(c.file); {
		case strings.HasPrefix(name, "go."):
			p.Compile = true
		case strings.Contains(name, "ocker"):
			p.ImageLegs = sorted(append(p.ImageLegs, string(servetest.LegAWS)))
		}

		p.Contrib = append(p.Contrib, slices.DeleteFunc(contribModules(), func(m string) bool { return !under(c.file, "contrib/"+m) })...)
	}

	p.Contrib = sorted(p.Contrib)

	if slices.Contains(p.Contrib, terraform) && len(p.Terraform) == 0 {
		p.Terraform = []string{awsServeLeg}
	}

	p.Tests = slices.DeleteFunc(sorted(p.Tests), func(t string) bool { return graphs[len(graphs)-1].tests[t] == nil })
}

// guardsOnly is what runs in the merge queue and on a push to development. The
// pull request tested its change; the guards read the whole tree, so they see what
// two changes do together.
func guardsOnly(changes []change) plan {
	return plan{Code: true, Text: textOnly(changes), Tests: []string{guards}, SkipTests: skipMutations(changes), Linted: true}
}
