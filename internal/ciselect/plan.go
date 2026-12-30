package main

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// guards holds the architecture guards, which read the whole repository.
const guards = "internal/archguard"

// coverage writes and checks the generated pages, coverageFile is the one the
// compat matrix reads.
const (
	coverage     = "internal/coveragegen"
	coverageFile = "docs/coverage/coverage.json"
)

// serverkit holds the listeners and the background work of the server.
const serverkit = "server/serverkit"

// harness holds the real-user harness.
const harness = "internal/servetest"

// markdown is the suffix of a page.
const markdown = ".md"

// documentReaders are the readers that check documents. They run when only
// documents changed.
func documentReaders() []string {
	return []string{guards, coverage, harness}
}

// serveDir is the server the real-user and Terraform jobs run.
const serveDir = "cmd/cloudemu"

// Clouds of the plan. Kubernetes and OpenShift run in the other leg.
const (
	aws   = "aws"
	azure = "azure"
	gcp   = "gcp"
	oci   = "oci"
	k8s   = "kubernetes"
	shift = "openshift"
)

// The Terraform leg of Kubernetes, and the contrib modules that run the server.
const (
	k8sLeg         = "k8s"
	awsServeLeg    = "aws-serve-1"
	terraform      = "terraform"
	testcontainers = "testcontainers"
	// serverDir is the module contrib/server, and the wire layer of the tree.
	serverDir = "server"
)

func clouds() []string { return []string{aws, azure, gcp, k8s, oci, shift} }

// contribModules are the modules with a job of their own.
func contribModules() []string {
	return []string{"dockerengine", "realengine", serverDir, terraform, testcontainers}
}

// everything are the files whose change runs everything: the module files, the
// images, ci.yml and this selection. ci.yml calls no file of .github/scripts
// (TestScriptsAreNotCI), so a script is read only by the guards.
func everything(file string) bool {
	switch path.Base(file) {
	case "go.mod", "go.sum", "go.work", "Dockerfile", ".dockerignore", "Makefile", ".golangci.yml", ".goreleaser.yaml":
		return true
	}

	return file == ".github/workflows/ci.yml" || under(file, "internal/ciselect")
}

// harnessReads reports a file the harness reads for whatever package calls it. A
// change of it counts as one of the harness.
func harnessReads(file string) bool {
	return file == servetest.RulesDoc || file == servetest.CatchAllFile
}

// readers are the packages with a test that reads the repository while it runs,
// by path or with go list or git, so the import graph does not show what it
// depends on. They run on every change. TestReadersAreListed keeps the list
// complete.
func readers() []string {
	return []string{
		serveDir, guards, "internal/clonegen", coverage, "internal/gcpenumgen",
		"internal/interceptgen", harness, harness + "/runcheck", "persist", "server/aws", "server/gcp",
		serverkit, "server/wire/azurearm", "server/wire/gcpenum", "server/wire/gcprest",
	}
}

// change is one changed file. docker says it is a document with a docker run
// line, whose commands the other real-user leg runs. edited says it is an
// ordinary file that was added or changed, not deleted, renamed, linked or made
// executable. embed says a Go file in a directory above it embeds files.
type change struct {
	file   string
	docker bool
	edited bool
	embed  bool
}

// plan is what CI runs for a change.
type plan struct {
	// Why is set when the change can break anything, and says why.
	Why string
	// Code is false when no job of the root module has work.
	Code bool
	// Text is true when only text changed that no program is built from
	// (textOnly): the jobs that only build or race the code are left out.
	Text bool
	// Tests are the packages to test.
	Tests []string
	// Legs are the Real-user legs, Terraform the legs of that job.
	Legs, Terraform []string
	// Clouds are the clouds whose code the server is built from changed.
	Clouds []string
	// Contrib are the contrib modules whose job runs.
	Contrib []string
	// ImageLegs are the Real-user legs that run on the images too.
	ImageLegs []string
	// Compat is true when the compat matrix or what it is made of changed, Release
	// when code of the CLI did, which has to type-check on every platform, Compile
	// when code did that the contrib modules are built on.
	Compat, Release, Compile bool
	// Small names the services of a small change, whose Tests, legs and rows are
	// the ones of these services.
	Small []string
	// Raced are the packages the Race job tests for the change, Race says whether
	// it has work, which it also has for a contrib module. Subset adds its fixed list.
	Raced        []string
	Race, Subset bool
	// Proven names the green run of the pull request, in the merge queue. What
	// that run did and nothing that landed later can break is left out.
	Proven string
	// Relint says that Go code landed after that run, so Lint runs again.
	Relint bool
	// Shared says why a change is not small.
	Shared string
	// The -skip patterns of the Test shards, of the Real-user and of the
	// Terraform legs, empty to run every test.
	SkipTests, SkipRows, SkipFixtures string
}

func terraformLegs() []string {
	return []string{
		"aws-inprocess-1", "aws-inprocess-2", awsServeLeg, "aws-serve-2", "azure-1", "azure-2", gcp, k8sLeg, oci,
	}
}

func realUserLegs() []string {
	out := make([]string, 0, len(servetest.Legs()))
	for _, l := range servetest.Legs() {
		out = append(out, string(l))
	}

	return out
}

// all is the plan of a change that can break any job: every test, every module
// and every leg on the binary. Of Terraform and of the images, whose legs take
// long, one leg runs.
func all(why string) plan {
	return plan{
		Why: why, Code: true, Clouds: clouds(), Legs: realUserLegs(),
		Terraform: []string{awsServeLeg}, ImageLegs: []string{string(servetest.LegAWS)},
		Contrib: contribModules(), Compat: true, Release: true, Compile: true, Race: true, Subset: true,
	}
}

// choose returns what a change can break. graphs are the root module at the
// base and at the head, contrib the contrib modules at both. A file it cannot
// place runs everything.
func choose(changes []change, graphs []*graph, contrib map[string][]*graph) plan {
	hit := hits{tests: map[string]bool{}, clouds: map[string]bool{}, contrib: map[string]bool{}}

	if p, ok := chooseByName(changes); ok {
		return p
	}

	for _, c := range changes {
		if c.docker {
			hit.code, hit.docker = true, true
		}

		if c.reading() {
			hit.read(c.file, graphs)

			continue
		}

		if why := hit.add(c, graphs, contrib); why != "" {
			return all(why)
		}
	}

	p := hit.plan(graphs)
	p.race(changes, graphs)
	p.Text = textOnly(changes)

	return p
}

// textOnly reports a change of nothing but text that no program is built from
// and no generator reads, so what is built, generated, raced or linted is the
// same as on the base. go:embed reaches only files below the package, on any
// platform and under any build tag, so a directory above that embeds nothing is
// proof. The generators read pages of docs/coverage only
// (TestGeneratorsReadKnownPages). In doubt it is false.
func textOnly(changes []change) bool {
	return len(changes) > 0 && !slices.ContainsFunc(changes, func(c change) bool {
		return !c.edited || c.embed || !page(c.file) || everything(c.file) || harnessReads(c.file) || generatedOrInput(c.file)
	})
}

// binary reports whether a job needs the result of Build: the code changed, or
// a leg runs the binary.
func (p *plan) binary() bool { return !p.Text || len(p.Legs) > 0 || len(p.Terraform) > 0 }

// chooseByName answers a change whose file names are enough: one that runs
// everything, and one of documents only.
func chooseByName(changes []change) (plan, bool) {
	documents := true

	for _, c := range changes {
		if everything(c.file) {
			return all(c.file + " can change any job"), true
		}

		documents = documents && document(c.file) && !c.docker && !c.embed
	}

	text := textOnly(changes)

	return plan{Tests: documentReaders(), Text: text}, documents
}

// reading reports a page that only tests can read: one outside the code, or
// one in a package that nothing embeds. A page of a contrib module with a docker
// run line stays with its module, whose image it documents.
func (c *change) reading() bool {
	if c.embed || harnessReads(c.file) {
		return false
	}

	return document(c.file) || page(c.file) && !generatedOrInput(c.file) && !(c.docker && under(c.file, "contrib"))
}

// alwaysChecked reports a generated page or a file of .github: their checks and
// the guards that read them run on every code change.
func (c *change) alwaysChecked() bool {
	return !c.embed && (under(c.file, "docs") && !strings.HasSuffix(c.file, ".go") || under(c.file, ".github"))
}

// generatedOrInput reports a file a generator writes or reads, or a test input.
func generatedOrInput(file string) bool {
	return under(file, "docs/compat") || under(file, "docs/coverage") || strings.Contains("/"+file, "/testdata/")
}

// document reports a page or picture outside the code. One in a package may be
// built into it or read by its tests.
func document(file string) bool {
	if under(file, "docs/compat") || under(file, "docs/coverage") {
		return false
	}

	return file == "LICENSE" || page(file) && !strings.Contains(file, "/") || under(file, "docs") && path.Ext(file) != ".go"
}

// page reports a file people read.
func page(file string) bool {
	return slices.Contains([]string{markdown, ".png", ".svg", ".jpg", ".gif"}, path.Ext(file))
}

// hits collects what the changed files reach.
type hits struct {
	code    bool
	docker  bool
	compat  bool
	release bool
	compile bool
	image   []string
	tests   map[string]bool
	clouds  map[string]bool
	contrib map[string]bool
}

// read adds the tests that may read a page nothing is built from: those that
// read documents, and those of its own package.
func (h *hits) read(file string, graphs []*graph) {
	for _, t := range documentReaders() {
		h.tests[t] = true
	}

	for _, g := range graphs {
		if dir, ok := g.owner(file); ok {
			h.tests[dir] = true
		}
	}
}

// add adds what the change reaches, or says why it cannot tell.
func (h *hits) add(c change, graphs []*graph, contrib map[string][]*graph) string {
	file := c.file

	if rest, ok := strings.CutPrefix(file, "contrib/"); ok {
		return h.addContrib(file, rest, contrib)
	}

	h.code = true
	h.compat = h.compat || compatInput(file)
	h.release = h.release || under(file, "internal/platformcheck")

	if c.alwaysChecked() {
		return ""
	}

	if h.rows(file) {
		return ""
	}

	h.modulesOn(file, graphs, contrib)

	if !h.place(file, graphs) && (c.embed || !page(file)) {
		return file + " belongs to no package"
	}

	return ""
}

// place adds what is built from a file at the base and at the head, and reports
// whether it belongs to a package.
func (h *hits) place(file string, graphs []*graph) bool {
	placed := false

	for _, g := range graphs {
		if harnessReads(file) {
			h.reach(file, harness, g)
		}

		if dir, ok := g.owner(file); ok {
			placed = true

			h.reach(file, dir, g)
		}
	}

	return placed
}

// modulesOn marks a change of code that a contrib module is built on: a renamed
// symbol breaks the module without a change of it.
func (h *hits) modulesOn(file string, graphs []*graph, contrib map[string][]*graph) {
	if h.compile || ownTest(file) || !strings.HasSuffix(file, ".go") {
		return
	}

	for _, g := range graphs {
		dir, ok := g.owner(file)
		if !ok {
			continue
		}

		for _, gs := range contrib {
			h.compile = h.compile || slices.ContainsFunc(gs, func(m *graph) bool { return m.uses(dir) })
		}
	}
}

// compatInput reports a file the compat matrix is made of: its page, its tests,
// its generator, and the coverage it is merged with.
func compatInput(file string) bool {
	return file == coverageFile || under(file, "docs/compat") || under(file, "compat") || under(file, "internal/compatgen")
}

// rows adds the job that reads a list of rows, and reports whether the file is
// one. The tests of the lists themselves run on every code change (readers).
func (h *hits) rows(file string) bool {
	list, ok := strings.CutPrefix(file, harness+"/runcheck/rows/")
	step, leg, _ := strings.Cut(strings.TrimSuffix(list, ".txt"), "/")
	module := strings.TrimPrefix(step, "contrib-")

	switch {
	case !ok:
		return false
	case slices.Contains(contribModules(), module):
		h.contrib[module] = true
	case (step == "realuser-image" || step == "realuser-terraform") && slices.Contains(realUserLegs(), leg):
		h.image = append(h.image, leg)
	case strings.HasPrefix(step, "nightly-"):
	default:
		h.every()
	}

	return true
}

// reach adds what one graph builds from a file of the package dir.
func (h *hits) reach(file, dir string, g *graph) {
	if ownTest(file) {
		h.tests[dir] = true
		h.testOnly(dir)

		return
	}

	for t, from := range g.tests {
		if from[dir] {
			h.tests[t] = true
		}
	}

	// Any file may call what one platform does not have, with or without a build
	// tag, and the check for all of them takes a minute.
	h.release = h.release || strings.HasSuffix(file, ".go") && g.users[dir][serveDir]

	// Every contrib job runs this program, which no module imports.
	if under(dir, harness+"/runcheck") {
		for _, m := range contribModules() {
			h.contrib[m] = true
		}
	}

	h.serve(dir, g)
}

// modules adds the contrib modules built from the package dir of one of them.
// A change of the root module, which each is built on, leaves them to the full run.
func (h *hits) modules(dir string, contrib map[string][]*graph) {
	for m, gs := range contrib {
		h.contrib[m] = h.contrib[m] || slices.ContainsFunc(gs, func(g *graph) bool { return g.uses(dir) })
	}
}

// ownTest reports a test file, which is built into the tests of its own package
// only.
func ownTest(file string) bool {
	return strings.HasSuffix(file, "_test.go") && !strings.Contains(file, "/testdata/")
}

// testOnly adds the real-user legs for a changed test file of the packages that
// hold their tests.
func (h *hits) testOnly(dir string) {
	if dir == serveDir || under(dir, harness) {
		h.every()
	}
}

func (h *hits) every() {
	for _, c := range clouds() {
		h.clouds[c] = true
	}
}

// serve adds the clouds whose real-user rows run the package dir: those whose
// providers or handlers are built from it. A package none of them is built from
// and the server is, is shared code.
func (h *hits) serve(dir string, g *graph) {
	if testCode(dir) {
		h.every()

		return
	}

	users := g.users[dir]
	if !users[serveDir] {
		return
	}

	found := false

	if under(dir, "providers") || under(dir, "server") || under(dir, "services") {
		for u := range users {
			if c := cloudOf(u); c != "" {
				h.clouds[c] = true
				found = true
			}
		}
	}

	if !found {
		h.every()
	}
}

// testCode reports a package the real-user tests themselves are made of.
func testCode(dir string) bool {
	return dir == serveDir || under(dir, harness) || under(dir, "internal/sdkconfig")
}

// cloudOf returns the cloud a package belongs to, "" for shared code.
func cloudOf(dir string) string {
	for _, c := range clouds() {
		if under(dir, "providers/"+c) || under(dir, "server/"+c) {
			return c
		}
	}

	return ""
}

// uses reports whether any test or package of the module is built from dir.
func (g *graph) uses(dir string) bool {
	for _, from := range g.tests {
		if from[dir] {
			return true
		}
	}

	return len(g.users[dir]) > 0
}

// addContrib adds the job of a changed contrib module. The modules the engines
// image is built from and the Terraform fixtures also reach the real-user jobs.
func (h *hits) addContrib(file, rest string, contrib map[string][]*graph) string {
	h.code = true

	m, _, _ := strings.Cut(rest, "/")
	if !slices.Contains(contribModules(), m) {
		// The npm and Python packages have workflows of their own.
		if m == "npm" || m == "python" {
			return ""
		}

		return file + " is in a contrib module without a job"
	}

	h.contrib[m] = true

	for _, gs := range contrib {
		for _, g := range gs {
			if dir, ok := g.owner(file); ok {
				h.modules(dir, contrib)
			}
		}
	}

	if m != testcontainers {
		h.every()
	}

	return ""
}

// plan turns the hits into the jobs to run.
func (h *hits) plan(graphs []*graph) plan {
	p := plan{Code: h.code, Tests: h.selected(graphs[len(graphs)-1])}

	for _, c := range clouds() {
		if h.clouds[c] {
			p.Clouds = append(p.Clouds, c)
		}
	}

	p.Compat, p.Release, p.Compile = h.compat, h.release, h.compile

	switch {
	case len(h.clouds) > 0:
		p.Legs = h.legs()
	case h.docker:
		p.Legs = []string{string(servetest.LegOther)}
	}

	// The documented docker run commands need the images, and the engines image is
	// built from these modules.
	if h.docker || h.contrib[serverDir] || h.contrib["realengine"] || h.contrib["dockerengine"] {
		h.image = append(h.image, string(servetest.LegOther))
	}

	p.ImageLegs = sorted(h.image)

	if h.contrib[terraform] {
		p.Terraform = terraformLegs()
	}

	p.Contrib = slices.DeleteFunc(contribModules(), func(m string) bool { return !h.contrib[m] })

	return p
}

// raceCore are the packages the locks, the shared stores and the background work
// of every service are made of. A change of one also races the fixed list of
// concurrent tests.
func raceCore() []string {
	return []string{"internal/memstore", "internal/lifecycle", "features/intercept", serverkit}
}

// race picks what the Race job tests: the packages with a changed Go file, as
// its script does, and for one without tests those whose tests import it.
func (p *plan) race(changes []change, graphs []*graph) {
	head := graphs[len(graphs)-1]

	for _, c := range changes {
		if !strings.HasSuffix(c.file, ".go") || strings.Contains(c.file, "/testdata/") {
			continue
		}

		p.Race = true

		dir := path.Dir(c.file)

		p.Subset = p.Subset || !ownTest(c.file) && slices.Contains(raceCore(), dir)

		switch {
		case head.tests[dir] != nil:
			p.Raced = append(p.Raced, dir)
		case head.packages[dir]:
			p.Raced = append(p.Raced, slices.Collect(maps.Keys(head.testers[dir]))...)
		}
	}

	p.Raced = sorted(p.Raced)
}

// selected are the reached packages that still have tests, and on a code change
// the readers.
func (h *hits) selected(head *graph) []string {
	if h.code {
		for _, r := range readers() {
			h.tests[r] = true
		}
	}

	return slices.DeleteFunc(slices.Sorted(maps.Keys(h.tests)), func(t string) bool { return head.tests[t] == nil })
}

// legs are the Real-user legs of the clouds, and other, which holds the rows
// that use several clouds.
func (h *hits) legs() []string {
	on := map[string]bool{
		string(servetest.LegAWS): h.clouds[aws], string(servetest.LegAWSState): h.clouds[aws],
		string(servetest.LegAzure): h.clouds[azure], string(servetest.LegGCP): h.clouds[gcp], string(servetest.LegOther): true,
	}

	return slices.DeleteFunc(realUserLegs(), func(l string) bool { return !on[l] })
}

// summary is what the run shows: what it leaves to a later run and why.
func (p *plan) summary(total int) string {
	var b strings.Builder

	switch {
	case p.Why != "":
		fmt.Fprintf(&b, "Every test runs: %s.\n\n- Test: all packages\n", p.Why)
	case !p.Code && len(p.Contrib) == 0 && len(p.Legs) == 0:
		return strings.TrimSpace("Of the tests, the ones that read documents run. " + p.textSummary())
	case p.Text:
		fmt.Fprintf(&b, "%s\n\n", p.textSummary())
	case len(p.Small) > 0:
		fmt.Fprintf(&b, "Only %s changed, so only their rows and tests run here.\n\n", strings.Join(p.Small, ", "))
	default:
		fmt.Fprintf(&b, "The change is shared (%s): every test built from it runs here.\n\n", cmp.Or(p.Shared, "the services are not known"))
	}

	if p.Why == "" {
		fmt.Fprintf(&b, "- Test: %d of %d packages\n", len(p.Tests), total)
	}

	b.WriteString(p.legSummary())

	if p.Proven != "" {
		fmt.Fprintf(&b, "- %s was green on this change. Only what landed after it can have broken runs again.\n", p.Proven)
	}

	return b.String()
}

// legSummary lists the legs that run and those left to the full run.
func (p *plan) legSummary() string {
	var b strings.Builder

	for _, l := range []struct {
		name      string
		every, on []string
	}{
		{realUserJob, realUserLegs(), p.Legs},
		{imageLegJob, realUserLegs(), p.ImageLegs},
		{terraformJob, terraformLegs(), p.Terraform},
		{contribJob, contribModules(), p.Contrib},
	} {
		if off := slices.DeleteFunc(slices.Clone(l.every), func(s string) bool { return slices.Contains(l.on, s) }); len(off) == 0 {
			fmt.Fprintf(&b, "- %s: all\n", l.name)
		} else {
			fmt.Fprintf(&b, "- %s: %s. Left to the full run on development, twice a day: %s\n", l.name, orNone(l.on), orNone(off))
		}
	}

	return b.String()
}

// textSummary says what a change of only text leaves out.
func (p *plan) textSummary() string {
	if !p.Text {
		return ""
	}

	return "Only text changed that no program is built from. Left out: " + strings.Join(p.textLeavesOut(), ", ") + "."
}

// codeJobs are the jobs that only build, lint or race the code.
func codeJobs() []string {
	return []string{raceJob, releaseJob, compatJob, compileJob, lintJob}
}

// textLeavesOut names the jobs a change of only text does not run.
func (p *plan) textLeavesOut() []string {
	if p.binary() {
		return codeJobs()
	}

	return append(codeJobs(), buildJob)
}

func orNone(l []string) string {
	if len(l) == 0 {
		return "none"
	}

	return strings.Join(l, ", ")
}
