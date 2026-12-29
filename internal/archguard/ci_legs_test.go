package archguard

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const ciFile = ".github/workflows/ci.yml"

// ciWorkflow is the part of the CI workflow the guard reads.
type ciWorkflow struct {
	On       map[string]any   `yaml:"on"`
	Defaults any              `yaml:"defaults"`
	Jobs     map[string]ciJob `yaml:"jobs"`
}

type ciJob struct {
	Name            string            `yaml:"name"`
	If              string            `yaml:"if"`
	Needs           ciList            `yaml:"needs"`
	ContinueOnError any               `yaml:"continue-on-error"`
	Defaults        any               `yaml:"defaults"`
	Env             map[string]string `yaml:"env"`
	Outputs         map[string]string `yaml:"outputs"`
	Permissions     map[string]string `yaml:"permissions"`
	Strategy        struct {
		Matrix map[string]any `yaml:"matrix"`
	} `yaml:"strategy"`
	Steps []ciStep `yaml:"steps"`
}

type ciStep struct {
	ID               string            `yaml:"id"`
	Name             string            `yaml:"name"`
	If               string            `yaml:"if"`
	Uses             string            `yaml:"uses"`
	With             map[string]any    `yaml:"with"`
	Run              string            `yaml:"run"`
	Env              map[string]string `yaml:"env"`
	WorkingDirectory string            `yaml:"working-directory"`
	ContinueOnError  any               `yaml:"continue-on-error"`
	Shell            string            `yaml:"shell"`
}

// ciList is a needs value: one job id or a list of them.
type ciList []string

func (l *ciList) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*l = ciList{n.Value}

		return nil
	}

	var list []string
	if err := n.Decode(&list); err != nil {
		return err
	}

	*l = list

	return nil
}

const (
	realUserGateName  = "Real-user (Docker)"
	realUserLegName   = "Real-user (${{ matrix.leg }})"
	realUserImageName = "Real-user image (${{ matrix.leg }})"
	imageJobName      = "Docker image"
	terraformGateName = "Contrib (terraform)"
	terraformLegName  = "Terraform (${{ matrix.leg }})"
	buildJobName      = "Build"
	nightlyJobName    = "Real-user nightly (${{ matrix.leg }})"
	raceJobName       = "Race (${{ matrix.shard }}/${{ strategy.job-total }})"
	nightlyRaceRun    = "go test -race -count=1 -timeout 40m $tree"
	changesJobName    = "Detect changes"
	goCacheJobName    = "Go cache (${{ matrix.cache }})"
	enginesJobName    = "Engines image"
	checksJobName     = "Checks"
	ratchetJobName    = checksJobName
	serveGuards       = "guards" // CLOUDEMU_SERVE value: serve starts only for guards
	enginesDockerfile = "contrib/server/Dockerfile"
	enginesImageEnv   = "CLOUDEMU_ENGINES_IMAGE"
)

// terraformClouds are the clouds whose Terraform legs run on every PR
// (OCI too, so every cloud is proven on each PR).
func terraformClouds() []string { return []string{"aws", "azure", "gcp", "k8s", "oci"} }

// fixedSkipMarkers are the only skip reasons servetest may print.
func fixedSkipMarkers() []string {
	return []string{"heavy", "other-leg", "other-mode", "real-user-job", "short", "tool-missing"}
}

// realUserTestDir holds the real-user tests outside servetest. Its skips go
// through servetest too, so the leg's skip check sees each of them.
const realUserTestDir = "cmd/cloudemu/"

// TestGuardRealUserLegs keeps CI running every real-user test and failing on
// a broken one. The Real-user and the Real-user image matrix run exactly
// servetest.Legs(), one in binary mode, waiting for the binary only, and one
// in image mode. Every go test step of the Real-user, Terraform
// and nightly jobs runs go test -json into a file and then runcheck on it
// (parseJSONStep), which fails the step on any skip other than another leg
// or another mode and unless exactly the rows listed for the step and leg
// ran; the binary and image steps run every test of their packages (no -run,
// -skip or -short). The "Real-user (Docker)" gate needs both matrices; the Test
// job starts serve only for guards (CLOUDEMU_SERVE=guards); every skip
// servetest prints carries one of the fixed markers; no job, step or check is
// report-only. The "Contrib (terraform)" gate needs the Terraform (<leg>)
// matrix, whose legs cover every cloud (a cloud's leg may be split by
// backend, as <cloud>-<backend>), require tofu and pick their rows with
// CLOUDEMU_TF_LEG. Nightly and on manual dispatch, "Real-user nightly" runs
// every leg with CLOUDEMU_SCALE=1, every round-trip mode on the image and the
// load rows on a race-built serve, and Race runs the whole tree with
// -timeout 40m. The other leg also runs the contrib/server engine rows and
// real kubectl and oc in blocking steps. The image job builds the engines
// image too, every image step names it in CLOUDEMU_ENGINES_IMAGE for the
// documented docker run rows, and the classifier runs them when an input of
// either image or a document with a docker run line changes. Every job keeps
// its go test -json files on every run.
func TestGuardRealUserLegs(t *testing.T) {
	wf := readCI(t, filepath.Join(repo(t).root, ciFile))

	var legs []string
	for _, l := range servetest.Legs() {
		legs = append(legs, string(l))
	}

	problems := checkRealUserCI(wf, legs)

	s := repo(t)
	markers := map[string]string{}

	for _, rel := range s.files {
		servetestSrc := strings.HasPrefix(rel, "internal/servetest/") && !strings.HasSuffix(rel, "_test.go")
		if !servetestSrc && !strings.HasPrefix(rel, realUserTestDir) {
			continue
		}

		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		if !servetestSrc {
			problems = append(problems, checkBareSkips(s.fset, f)...)

			continue
		}

		problems = append(problems, checkSkipCalls(s.fset, f)...)
		maps.Copy(markers, skipMarkerConsts(f))
	}

	problems = append(problems, checkMarkerSet(markers)...)

	for _, p := range problems {
		t.Error(p)
	}
}

func readCI(t *testing.T, path string) ciWorkflow {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var wf ciWorkflow
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatalf("%s: %v", path, err)
	}

	return wf
}

// checkRealUserCI returns every way the workflow breaks the rules.
func checkRealUserCI(wf ciWorkflow, legs []string) []string {
	var out []string

	imageID := jobByName(wf, imageJobName)
	gate := wf.Jobs[jobByName(wf, realUserGateName)]

	for _, name := range []string{realUserLegName, realUserImageName} {
		id := jobByName(wf, name)
		if id == "" {
			out = append(out, fmt.Sprintf("no job named %q", name))

			continue
		}

		out = append(out, checkLegs(name, wf.Jobs[id], legs)...)

		if !slices.Contains(gate.Needs, id) || !strings.Contains(runs(gate), "needs."+id+".result") {
			out = append(out, fmt.Sprintf("a gate job %q must need %s and fail unless it succeeded", realUserGateName, id))
		}
	}

	out = append(out, checkRealUserNeeds(wf, imageID)...)

	if !testJobStartsOnlyGuards(wf) {
		out = append(out, "the Test job's go test step must set CLOUDEMU_SERVE=guards")
	}

	out = append(out, checkTerraformCI(wf)...)
	out = append(out, checkNightlyCI(wf, legs)...)
	out = append(out, checkEnginesImageCI(wf)...)
	out = append(out, checkFailedTestsShown(wf)...)
	out = append(out, checkJSONKept(wf)...)
	out = append(out, checkShells(wf)...)
	out = append(out, checkConditions(wf)...)
	out = append(out, checkLintPinned(wf)...)
	out = append(out, checkRatchetCI(wf)...)
	out = append(out, checkRowsFile(wf, rootOf())...)

	return append(out, checkFailsThePR(wf, imageID)...)
}

// checkNightlyCI wants the night run and a manual dispatch to run the nightly
// extras: "Real-user nightly" only on those events, over servetest.Legs(),
// needing the Build and image jobs, with CLOUDEMU_SCALE=1 for every step; a
// binary step over the whole package; an image step with
// CLOUDEMU_DOCKER_MODES=all; TestServeLoad on a serve the harness builds with
// -race (CLOUDEMU_SERVE_RACE=1 and no CLOUDEMU_BIN). Every step follows the
// mode step rules. Race runs the whole tree on both events.
func checkNightlyCI(wf ciWorkflow, legs []string) []string {
	var out []string

	for _, event := range []string{"schedule", "workflow_dispatch"} {
		if _, ok := wf.On[event]; !ok {
			out = append(out, fmt.Sprintf("the workflow must run on %s", event))
		}
	}

	if race := wf.Jobs[jobByName(wf, raceJobName)]; !nightlyRaceStep(race) {
		out = append(out, fmt.Sprintf("the %q job must run %q at night and on workflow_dispatch, with CLOUDEMU_SERVE=guards",
			raceJobName, nightlyRaceRun))
	}

	id := jobByName(wf, nightlyJobName)
	if id == "" {
		return append(out, fmt.Sprintf("no job named %q", nightlyJobName))
	}

	j := wf.Jobs[id]

	if !onlyNightly(j.If) {
		out = append(out, fmt.Sprintf("%q must run only on schedule at night and on workflow_dispatch", nightlyJobName))
	}

	if got := matrixValues(j.Strategy.Matrix["leg"]); !slices.Equal(got, legs) {
		out = append(out, fmt.Sprintf("%q matrix legs %v, want servetest.Legs() %v", nightlyJobName, got, legs))
	}

	if j.Env["CLOUDEMU_LEG"] != "${{ matrix.leg }}" || j.Env["CLOUDEMU_HEAVY"] != "1" || j.Env["CLOUDEMU_SCALE"] != "1" {
		out = append(out, fmt.Sprintf("%q must set CLOUDEMU_LEG=${{ matrix.leg }}, CLOUDEMU_HEAVY=1 and CLOUDEMU_SCALE=1", nightlyJobName))
	}

	if !needsAll(wf, j, buildJobName, imageJobName, enginesJobName) {
		out = append(out, fmt.Sprintf("%q must need the %q, %q and %q jobs", nightlyJobName, buildJobName, imageJobName, enginesJobName))
	}

	out = append(out, checkEnginesLoaded(nightlyJobName, j)...)

	return append(out, checkNightlySteps(j)...)
}

// checkNightlySteps counts the three kinds of nightly go test steps by
// their runcheck step name and applies the JSON step rules to each.
func checkNightlySteps(j ciJob) []string {
	var out []string

	var binary, image, race int

	for _, st := range j.Steps {
		if !strings.Contains(st.Run, "go test") {
			continue
		}

		js, problems := parseJSONStep(nightlyJobName, st)
		out = append(out, problems...)

		switch js.kind {
		case "nightly-race":
			if st.Env["CLOUDEMU_SERVE_RACE"] == "1" && st.Env["CLOUDEMU_BIN"] == "" && j.Env["CLOUDEMU_BIN"] == "" &&
				strings.Contains(st.Run, "TestServeLoad") {
				race++
			}
		case "nightly-image":
			if st.Env["CLOUDEMU_IMAGE"] != "" && st.Env["CLOUDEMU_DOCKER_MODES"] == "all" && !filtersTests(js.goTest) {
				image++
			}

			out = append(out, checkEnginesEnv(nightlyJobName, st)...)
		case "nightly-binary":
			if st.Env["CLOUDEMU_BIN"] != "" && st.Env["CLOUDEMU_IMAGE"] == "" && !filtersTests(js.goTest) &&
				strings.Contains(js.goTest, "./cmd/cloudemu") {
				binary++
			}
		default:
			out = append(out, fmt.Sprintf("%q step %q: runcheck step %q is not a nightly step", nightlyJobName, st.Name, js.kind))
		}
	}

	if binary != 1 {
		out = append(out, fmt.Sprintf("%q runs %d whole-package binary steps, want one", nightlyJobName, binary))
	}

	if image != 1 {
		out = append(out, fmt.Sprintf("%q runs %d image steps with CLOUDEMU_DOCKER_MODES=all, want one", nightlyJobName, image))
	}

	if race != 1 {
		out = append(out, fmt.Sprintf("%q runs %d race-built TestServeLoad steps (CLOUDEMU_SERVE_RACE=1, no CLOUDEMU_BIN), want one",
			nightlyJobName, race))
	}

	return out
}

// onlyNightly reports whether a job condition requires the night run or a
// manual dispatch.
func onlyNightly(cond string) bool {
	return strings.Contains(cond, "github.event.schedule == '"+nightly+"' || github.event_name == 'workflow_dispatch'") &&
		!strings.Contains(cond, "pull_request")
}

// nightlyRaceStep reports whether the Race job runs the whole tree with the
// nightly timeout on both nightly events, starting serve only for guards
// (CLOUDEMU_SERVE=guards): otherwise the real-user rows of every leg run in
// that one go test.
func nightlyRaceStep(j ciJob) bool {
	for _, st := range j.Steps {
		if strings.Contains(st.Run, nightlyRaceRun) && strings.Contains(st.Run, `= "schedule"`) &&
			strings.Contains(st.Run, `= "workflow_dispatch"`) &&
			(st.Env["CLOUDEMU_SERVE"] == serveGuards || j.Env["CLOUDEMU_SERVE"] == serveGuards) {
			return true
		}
	}

	return false
}

// checkTerraformCI wants the "Contrib (terraform)" gate over the
// Terraform (<leg>) matrix, whose legs cover every cloud, as <cloud> or split
// by backend as <cloud>-<backend>: each leg needs the Build job (for its
// binary), fails when tofu is missing, selects its rows with CLOUDEMU_TF_LEG
// and runs
// go test with -count=1, because the test cache cannot see the binary, and
// with -json under the mode step skip rule, so a leg whose rows all skip
// fails.
func checkTerraformCI(wf ciWorkflow) []string {
	var out []string

	legID := jobByName(wf, terraformLegName)
	if legID == "" {
		return []string{fmt.Sprintf("no job named %q", terraformLegName)}
	}

	leg := wf.Jobs[legID]

	legs := matrixValues(leg.Strategy.Matrix["leg"])
	for _, c := range terraformClouds() {
		if !slices.ContainsFunc(legs, func(l string) bool { return l == c || strings.HasPrefix(l, c+"-") }) {
			out = append(out, fmt.Sprintf("%q matrix %v has no %s leg", terraformLegName, legs, c))
		}
	}

	if !slices.Contains(strings.Split(leg.Env["CLOUDEMU_REQUIRE_TOOLS"], ","), "tofu") ||
		leg.Env["CLOUDEMU_TF_LEG"] != "${{ matrix.leg }}" {
		out = append(out, fmt.Sprintf("%q must set CLOUDEMU_REQUIRE_TOOLS=tofu and CLOUDEMU_TF_LEG=${{ matrix.leg }}", terraformLegName))
	}

	if build := jobByName(wf, buildJobName); build == "" || !slices.Contains(leg.Needs, build) {
		out = append(out, fmt.Sprintf("%q must need the %q job", terraformLegName, buildJobName))
	}

	if !strings.Contains(runs(leg), "go test -count=1") {
		out = append(out, fmt.Sprintf("%q must run go test -count=1", terraformLegName))
	}

	for _, st := range leg.Steps {
		if !strings.Contains(st.Run, "go test") {
			continue
		}

		js, problems := parseJSONStep(terraformLegName, st)
		out = append(out, problems...)

		if js.kind != "" && (js.kind != "terraform" || js.leg != "$CLOUDEMU_TF_LEG") {
			out = append(out, fmt.Sprintf("%q step %q must check its rows as terraform/$CLOUDEMU_TF_LEG", terraformLegName, st.Name))
		}
	}

	if gateID := jobByName(wf, terraformGateName); gateID == "" {
		out = append(out, fmt.Sprintf("no gate job named %q", terraformGateName))
	} else if gate := wf.Jobs[gateID]; !slices.Contains(gate.Needs, legID) || !strings.Contains(runs(gate), "needs."+legID+".result") {
		out = append(out, fmt.Sprintf("%q must need %s and fail unless it succeeded", terraformGateName, legID))
	}

	return out
}

// realUserKinds are the runcheck steps each Real-user job runs, each once: the
// binary job what needs no image, so its legs start once the binary is built.
func realUserKinds() map[string][]string {
	return map[string][]string{
		realUserLegName:   {"realuser-binary", "realuser-engine", "realuser-kubectl"},
		realUserImageName: {"realuser-image", "realuser-terraform"},
	}
}

// checkLegs checks one Real-user job: its matrix, its environment and exactly
// the go test steps of realUserKinds.
func checkLegs(job string, j ciJob, legs []string) []string {
	var out []string

	if got := matrixValues(j.Strategy.Matrix["leg"]); !slices.Equal(got, legs) {
		out = append(out, fmt.Sprintf("%q matrix legs %v, want servetest.Legs() %v", job, got, legs))
	}

	if j.Env["CLOUDEMU_LEG"] != "${{ matrix.leg }}" || j.Env["CLOUDEMU_HEAVY"] != "1" {
		out = append(out, fmt.Sprintf("%q must set CLOUDEMU_LEG=${{ matrix.leg }} and CLOUDEMU_HEAVY=1", job))
	}

	kinds := map[string]int{}

	for _, st := range j.Steps {
		if !strings.Contains(st.Run, "go test") {
			continue
		}

		js, problems := parseJSONStep(job, st)
		out = append(out, problems...)
		kinds[js.kind]++

		if js.kind != "" && js.leg != "$CLOUDEMU_LEG" {
			out = append(out, fmt.Sprintf("Real-user step %q must check its rows per $CLOUDEMU_LEG", st.Name))
		}

		if js.kind != "" && !slices.Contains(realUserKinds()[job], js.kind) {
			out = append(out, fmt.Sprintf("%q step %q: runcheck step %q is not a step of this job", job, st.Name, js.kind))
		}

		out = append(out, checkRealUserStep(st, js, legs)...)
	}

	for _, kind := range realUserKinds()[job] {
		if kinds[kind] != 1 {
			out = append(out, fmt.Sprintf("%q runs %d %s steps, want one", job, kinds[kind], kind))
		}
	}

	return out
}

// checkRealUserStep applies the rules of a step's kind.
func checkRealUserStep(st ciStep, js jsonStep, legs []string) []string {
	switch js.kind {
	case "realuser-terraform":
		return checkTerraformImageStep(st, legs)
	case "realuser-engine":
		return checkEngineStep(st)
	case "realuser-kubectl":
		return checkKubectlStep(st)
	case "realuser-binary", "realuser-image":
		return checkModeStep(st, js)
	}

	return nil
}

// checkRealUserNeeds wants the binary legs to start once the binary exists,
// not to wait for an image, and the image legs to load both images.
func checkRealUserNeeds(wf ciWorkflow, imageID string) []string {
	var out []string

	build := jobByName(wf, buildJobName)
	binary, image := wf.Jobs[jobByName(wf, realUserLegName)], wf.Jobs[jobByName(wf, realUserImageName)]

	if !slices.Contains(binary.Needs, build) || slices.Contains(binary.Needs, imageID) {
		out = append(out, fmt.Sprintf("%q must need the %q job for its binary and not wait for %q", realUserLegName, buildJobName, imageJobName))
	}

	if !needsAll(wf, image, buildJobName, imageJobName, enginesJobName) {
		out = append(out, fmt.Sprintf("%q must need the %q, %q and %q jobs", realUserImageName, buildJobName, imageJobName, enginesJobName))
	}

	return append(out, checkEnginesLoaded(realUserImageName, image)...)
}

// needsAll reports whether j needs each job of names.
func needsAll(wf ciWorkflow, j ciJob, names ...string) bool {
	return !slices.ContainsFunc(names, func(name string) bool {
		id := jobByName(wf, name)

		return id == "" || !slices.Contains(j.Needs, id)
	})
}

// checkKubectlStep wants real kubectl and oc, required (a missing one fails
// the step), over the kubectl-tagged tests of server/kubernetes, in the
// other leg only.
func checkKubectlStep(st ciStep) []string {
	tools := strings.Split(st.Env["CLOUDEMU_REQUIRE_TOOLS"], ",")

	if strings.TrimSpace(st.If) != "matrix.leg == 'other'" || !strings.Contains(st.Run, "-tags kubectl") ||
		!strings.Contains(st.Run, "./server/kubernetes") || !slices.Contains(tools, "kubectl") || !slices.Contains(tools, "oc") {
		return []string{fmt.Sprintf("kubectl step %q must run go test -tags kubectl ./server/kubernetes in the other leg "+
			"with CLOUDEMU_REQUIRE_TOOLS=kubectl,oc", st.Name)}
	}

	return nil
}

// checkEnginesImageCI wants the engines image job to build the engines image from
// contrib/server/Dockerfile with its own GitHub Actions cache scope, and the
// classifier to run the documented docker run rows when they can change: an
// input of the engines image, or any Markdown file with a docker run line.
func checkEnginesImageCI(wf ciWorkflow) []string {
	var out []string

	built := false

	for _, st := range wf.Jobs[jobByName(wf, enginesJobName)].Steps {
		if strings.HasPrefix(st.Uses, "docker/build-push-action") && st.With["file"] == enginesDockerfile &&
			strings.Contains(fmt.Sprint(st.With["cache-from"]), "type=gha,scope=engines") {
			built = true
		}
	}

	if !built {
		out = append(out, fmt.Sprintf("the %q job must build %s with cache-from type=gha,scope=engines", enginesJobName, enginesDockerfile))
	}

	classify := runs(wf.Jobs[jobByName(wf, changesJobName)])

	if !strings.Contains(classify, "contrib/server/*|contrib/realengine/*|contrib/dockerengine/*) root=true") {
		out = append(out, fmt.Sprintf("%q must count contrib/server, contrib/realengine and contrib/dockerengine as root: "+
			"they build the engines image", changesJobName))
	}

	if arms := markdownArms(classify); len(arms) != 1 || arms[0] != "*.md) root=true" {
		out = append(out, fmt.Sprintf("%q must count every Markdown file as root, in one *.md arm "+
			"(TestGuardDocumentedDockerCommands reads them all, and internal/ciselect runs their commands); arms %q", changesJobName, arms))
	}

	return out
}

// markdownArms returns each case arm of the classifier whose pattern names
// *.md (as part of a longer pattern too), with the command the guard wants
// after it: "*.md) root=true".
func markdownArms(classify string) []string {
	var out []string

	for _, m := range regexp.MustCompile(`(?m)^\s*([^\s()#]*\*\.md[^\s()#]*\)(?: root=true)?)`).FindAllStringSubmatch(classify, -1) {
		out = append(out, m[1])
	}

	return out
}

// checkEnginesEnv wants an image step to name the engines image in every leg,
// so the documented docker run rows and TestServeEnginesImage run on it
// instead of skipping.
func checkEnginesEnv(job string, st ciStep) []string {
	switch v := st.Env[enginesImageEnv]; {
	case v == "":
		return []string{fmt.Sprintf("%q step %q must set %s for the documented docker run rows", job, st.Name, enginesImageEnv)}
	case strings.Contains(v, "matrix.leg"):
		return []string{fmt.Sprintf("%q step %q must set %s in every leg, not by leg (%s): every leg runs TestServeEnginesImage",
			job, st.Name, enginesImageEnv, v)}
	}

	return nil
}

// enginesArtifact is the artifact the image job saves the engines image in.
const enginesArtifact = "cloudemu-engines-image"

// checkEnginesLoaded wants a Real-user job to download and load the engines
// image in every leg, with no if, since every leg runs its rows on it.
func checkEnginesLoaded(job string, j ciJob) []string {
	var download, load bool

	for _, st := range j.Steps {
		switch {
		case st.With["name"] == enginesArtifact:
			download = st.If == ""
		case strings.Contains(st.Run, enginesArtifact+".tar.gz") && strings.Contains(st.Run, "docker load"):
			load = st.If == ""
		}
	}

	if !download || !load {
		return []string{fmt.Sprintf("%q must download the %s artifact and docker load it in every leg (no if): "+
			"every leg runs TestServeEnginesImage", job, enginesArtifact)}
	}

	return nil
}

// engineStepDir is where the Real-user engine step runs its tests.
const engineStepDir = "contrib/server"

// checkEngineStep wants the contrib/server engine rows in the other leg only,
// blocking: a failing row fails the leg.
func checkEngineStep(st ciStep) []string {
	var out []string

	if strings.TrimSpace(st.If) != "matrix.leg == 'other'" {
		out = append(out, fmt.Sprintf("engine step %q must run only in the other leg (if: matrix.leg == 'other'), got %q", st.Name, st.If))
	}

	if st.WorkingDirectory != engineStepDir || !strings.Contains(st.Run, "go test -count=1") || !strings.Contains(st.Run, " -run ") ||
		truthy(st.ContinueOnError) {
		out = append(out, fmt.Sprintf("engine step %q must run go test -count=1 -run <rows> in %s and fail the leg on a failure",
			st.Name, engineStepDir))
	}

	if st.Env["CLOUDEMU_BIN"] != "" {
		out = append(out, fmt.Sprintf("engine step %q sets CLOUDEMU_BIN, but its rows start the %s app in process and never read it",
			st.Name, engineStepDir))
	}

	return out
}

// realUserTFFixtures are the Terraform fixtures each Real-user leg runs on
// the image, as the step's -run alternation: every cloud's core fixture, and
// the other leg runs the Kubernetes and the OCI ones. A leg without a fixture
// (aws-state) does not run the step.
func realUserTFFixtures() map[string]string {
	return map[string]string{"aws": "core-services", "azure": "azure-core", "gcp": "gcp-core", "other": "k8s-core|oci-core"}
}

// checkTerraformImageStep wants the leg's fixtures run on the image from
// contrib/terraform, on every leg that has some.
func checkTerraformImageStep(st ciStep, legs []string) []string {
	var out []string

	if st.Env["CLOUDEMU_IMAGE"] == "" || st.WorkingDirectory != "contrib/terraform" || !strings.Contains(st.Run, "go test -count=1") ||
		!strings.Contains(st.Run, `-run "TestTerraformLifecycle/^(${fixture})\$/serve/"`) {
		out = append(out, fmt.Sprintf("Terraform step %q must run go test -count=1 -run \"TestTerraformLifecycle/^(${fixture})\\$/serve/\" "+
			"in contrib/terraform with CLOUDEMU_IMAGE", st.Name))
	}

	var on []string

	for _, m := range stepLegs.FindAllStringSubmatch(st.If, -1) {
		on = append(on, m[1])
	}

	if want := slices.Sorted(maps.Keys(realUserTFFixtures())); !slices.Equal(slices.Sorted(slices.Values(on)), want) {
		out = append(out, fmt.Sprintf("Terraform step %q must run on the legs %v, runs if %q", st.Name, want, st.If))
	}

	for _, leg := range legs {
		if realUserTFFixtures()[leg] == "" {
			continue
		}

		want := leg + ") fixture='" + realUserTFFixtures()[leg] + "' ;;"
		if !strings.Contains(st.Run, want) {
			out = append(out, fmt.Sprintf("Terraform step %q must run fixtures %q on the %s leg", st.Name, realUserTFFixtures()[leg], leg))
		}
	}

	return out
}

// checkFailedTestsShown wants every job that runs go test -json to print the
// failed tests when it fails. The JSON goes to a file, so without that step a
// red job's log shows only the exit code.
func checkFailedTestsShown(wf ciWorkflow) []string {
	var out []string

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		j := wf.Jobs[id]

		if slices.ContainsFunc(j.Steps, runsJSONTests) && !slices.ContainsFunc(j.Steps, showsFailedTests) {
			out = append(out, fmt.Sprintf("%s: job %q runs go test -json but has no if: failure() step that prints the failed "+
				"tests with jq", id, j.Name))
		}
	}

	return out
}

func runsJSONTests(st ciStep) bool {
	return strings.Contains(st.Run, "go test") && strings.Contains(st.Run, " -json")
}

func showsFailedTests(st ciStep) bool {
	return strings.Contains(st.If, "failure()") && strings.Contains(st.Run, "jq ") && strings.Contains(st.Run, `.Action == "fail"`)
}

// ratchetBaseRef is the revision the Checks job compares with: the base
// branch of a pull request, development for a release to master and for a
// dispatch run on any branch but master, and else the branch itself. master has
// the lists of the last release, so against it each release would fail. A
// dispatch run that compared its branch with itself would pass with lines the
// pull request then fails on.
const ratchetBaseRef = queueBase + "format('origin/{0}', github.base_ref == 'master' && 'development' || github.base_ref || " +
	"(github.event_name == 'workflow_dispatch' && github.ref_name != 'master' && 'development') || github.ref_name) }}"

// ratchetRun is the command that runs the guards of baseGuards.
func ratchetRun() string {
	return "go test -count=1 -run '^(" + strings.Join(baseGuards(), "|") + ")$' ./internal/archguard"
}

// checkRatchetCI wants the Checks job to run every guard of baseGuards on
// every event, with CLOUDEMU_RATCHET_BASE set to ratchetBaseRef and a
// full-history checkout that has the base branch's files.
func checkRatchetCI(wf ciWorkflow) []string {
	id := jobByName(wf, ratchetJobName)
	if id == "" {
		return []string{fmt.Sprintf("no job named %q", ratchetJobName)}
	}

	j := wf.Jobs[id]

	var out []string

	if j.If != "" {
		out = append(out, fmt.Sprintf("%q must run on every event, got if: %s", ratchetJobName, j.If))
	}

	if !slices.ContainsFunc(j.Steps, func(st ciStep) bool {
		return strings.HasPrefix(st.Uses, "actions/checkout") && fmt.Sprint(st.With["fetch-depth"]) == "0"
	}) {
		out = append(out, fmt.Sprintf("%q must check out with fetch-depth: 0", ratchetJobName))
	}

	if !slices.ContainsFunc(j.Steps, func(st ciStep) bool {
		return strings.TrimSpace(st.Run) == ratchetRun() && st.Env[envRatchetBase] == ratchetBaseRef
	}) {
		out = append(out, fmt.Sprintf("%q must run %s with %s set to %s", ratchetJobName, ratchetRun(), envRatchetBase, ratchetBaseRef))
	}

	return out
}

// lintInstall matches the golangci-lint install script of a release and the
// release it installs.
var lintInstall = regexp.MustCompile(`(?m)golangci/golangci-lint/(v\d+\.\d+\.\d+)/install\.sh \| sh -s -- .* (v\d+\.\d+\.\d+)\s*$`)

// lintInstallRetry is what every golangci-lint install step runs so a network
// blip neither turns the PR red nor installs a half-downloaded script: the
// pipe fails when curl fails, curl retries, and the step retries the install.
func lintInstallRetry() []string {
	return []string{"set -o pipefail", "curl -sSfL --retry 5 --retry-all-errors ", "for attempt in "}
}

// checkLintPinned wants every golangci-lint install to fetch the script of one
// exact release and install that release, the same in every job, with
// lintInstallRetry. Lint fails the PR, so an unpinned install lets a new
// linter release turn every PR red with no code change.
func checkLintPinned(wf ciWorkflow) []string {
	var out []string

	versions := map[string]bool{}

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		for _, st := range wf.Jobs[id].Steps {
			if !strings.Contains(st.Run, "golangci-lint/") || !strings.Contains(st.Run, "install.sh") {
				continue
			}

			m := lintInstall.FindStringSubmatch(st.Run)
			if m == nil || m[1] != m[2] {
				out = append(out, fmt.Sprintf("%s: step %q must install golangci-lint from .../golangci-lint/vX.Y.Z/install.sh "+
					"with the same vX.Y.Z", id, st.Name))

				continue
			}

			versions[m[1]] = true

			for _, want := range lintInstallRetry() {
				if !strings.Contains(st.Run, want) {
					out = append(out, fmt.Sprintf("%s: step %q must run %q: the install retries and fails on a failed "+
						"download", id, st.Name, strings.TrimSpace(want)))
				}
			}
		}
	}

	if len(versions) > 1 {
		out = append(out, fmt.Sprintf("the golangci-lint installs use versions %v, want one", slices.Sorted(maps.Keys(versions))))
	}

	return out
}

// lintRun matches a golangci-lint run command, quoted binary path or not.
var lintRun = regexp.MustCompile(`golangci-lint"?\s+run\b`)

// lintCommand is the one way CI runs golangci-lint: every package, every
// finding of the lines the pull request changes, and a failing exit code. It
// looks the base up first: golangci-lint passes when it does not know it.
// lintBaseRef is the base it gets in BASE: the branch of the pull request,
// and development for a release to master, like ratchetBaseRef.
const (
	lintCommand = `git rev-parse --verify --quiet "$BASE^{commit}"
"$(go env GOPATH)/bin/golangci-lint" run --timeout=20m --new-from-rev="$BASE" ./...`
	lintBaseRef = queueBase + "format('origin/{0}', github.base_ref == 'master' && 'development' || github.base_ref || 'development') }}"
	// unusedCommand finds dead code in the whole module: the changed line is
	// the one that dropped the last caller, not the function without one.
	unusedCommand = `"$(go env GOPATH)/bin/golangci-lint" run --enable-only=unused --timeout=20m ./...`
)

// realUserPackages are the packages a Real-user mode step runs whole.
const realUserPackages = "./cmd/cloudemu ./internal/servetest"

// checkModeStep wants a binary or image mode step to run every test of the
// real-user packages: no -run, -skip or -short, and CLOUDEMU_IMAGE (with the
// engines image) exactly on the image step.
func checkModeStep(st ciStep, js jsonStep) []string {
	var out []string

	if !strings.Contains(js.goTest, " "+realUserPackages+" ") || filtersTests(js.goTest) {
		out = append(out, fmt.Sprintf("mode step %q must run every test of %s (no -run, -skip or -short)", st.Name, realUserPackages))
	}

	switch image := st.Env["CLOUDEMU_IMAGE"] != ""; {
	case js.kind == "realuser-image" && !image, js.kind == "realuser-binary" && image:
		out = append(out, fmt.Sprintf("mode step %q (%s) must set CLOUDEMU_IMAGE only on the image step", st.Name, js.kind))
	case image:
		out = append(out, checkEnginesEnv(realUserImageName, st)...)
	}

	return out
}

func testJobStartsOnlyGuards(wf ciWorkflow) bool {
	for _, j := range wf.Jobs {
		if !strings.HasPrefix(j.Name, "Test (") {
			continue
		}

		for _, st := range j.Steps {
			if strings.Contains(st.Run, "go test") && (st.Env["CLOUDEMU_SERVE"] == serveGuards || j.Env["CLOUDEMU_SERVE"] == serveGuards) {
				return true
			}
		}
	}

	return false
}

// reportOnly matches a command list that turns a failure into a pass.
var reportOnly = regexp.MustCompile(`\|\|\s*(echo|true|:)\b`)

// checkFailsThePR finds report-only settings: every
// check fails the PR, so no job or step of the workflow may have
// continue-on-error or end a failing command with || echo, || true or || :.
func checkFailsThePR(wf ciWorkflow, imageID string) []string {
	var out []string

	if !hasPlainStep(wf.Jobs[jobByName(wf, "Lint")], unusedCommand, "") {
		out = append(out, fmt.Sprintf("the Lint job must run %s: --new-from-rev misses code that lost its last caller", unusedCommand))
	}

	for id, j := range wf.Jobs {
		for _, st := range j.Steps {
			lint := lintRun.MatchString(st.Run) && strings.TrimSpace(st.Run) != unusedCommand
			if lint && (strings.TrimSpace(st.Run) != lintCommand || st.Env["BASE"] != lintBaseRef) {
				out = append(out, fmt.Sprintf("%s: step %q must run exactly %s with BASE set to %s: other flags or packages would let "+
					"findings pass", id, st.Name, lintCommand, lintBaseRef))
			}

			if truthy(st.ContinueOnError) || reportOnly.MatchString(st.Run) {
				out = append(out, fmt.Sprintf("%s: step %q is report-only (continue-on-error, || echo, || true or || :)", id, st.Name))
			}
		}

		if truthy(j.ContinueOnError) {
			out = append(out, fmt.Sprintf("%s: job %q has continue-on-error", id, j.Name))
		}
	}

	if !slices.ContainsFunc(wf.Jobs[jobByName(wf, "Lint")].Steps, func(st ciStep) bool {
		return strings.TrimSpace(st.Run) == lintCommand && st.WorkingDirectory == ""
	}) {
		out = append(out, "the Lint job must lint the root module, from the root of the repository")
	}

	if !strings.Contains(runs(wf.Jobs[jobByName(wf, "Format")]), `test -z "$unformatted"`) {
		out = append(out, `the Format job must fail when gofmt -l lists a file (test -z "$unformatted")`)
	}

	tc := wf.Jobs[jobByName(wf, "Contrib (testcontainers)")]
	if !slices.Contains(tc.Needs, imageID) || !stepWithEnv(tc, "go test", "CLOUDEMU_TEST_IMAGE") {
		out = append(out, "Contrib (testcontainers) must need the image job and run its tests with CLOUDEMU_TEST_IMAGE")
	}

	slices.Sort(out)

	return out
}

func stepWithEnv(j ciJob, run, env string) bool {
	for _, st := range j.Steps {
		if strings.Contains(st.Run, run) && st.Env[env] != "" {
			return true
		}
	}

	return false
}

func jobByName(wf ciWorkflow, name string) string {
	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		if wf.Jobs[id].Name == name {
			return id
		}
	}

	return ""
}

func runs(j ciJob) string {
	var b strings.Builder

	for _, st := range j.Steps {
		b.WriteString(st.Run)
		b.WriteString("\n")
	}

	return b.String()
}

func matrixValues(v any) []string {
	list, _ := v.([]any)

	// The selection picks some of the values, or none of its outputs is set and
	// the whole list runs. checkSelection holds the outputs.
	if text, ok := v.(string); ok {
		if m := selectedMatrix.FindStringSubmatch(text); m != nil {
			_ = json.Unmarshal([]byte(m[1]), &list)
		}
	}

	out := make([]string, 0, len(list))

	for _, e := range list {
		out = append(out, fmt.Sprint(e))
	}

	return out
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x != "" && x != "false"
	default:
		return v != nil
	}
}

// checkSkipCalls flags a Skip, Skipf or SkipNow call outside skipf, and a
// skipf call whose marker is not a named constant.
func checkSkipCalls(fset *token.FileSet, f *ast.File) []string {
	var out []string

	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}

			pos := fset.Position(call.Pos())
			where := fmt.Sprintf("%s:%d", pos.Filename, pos.Line)

			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && strings.HasPrefix(sel.Sel.Name, "Skip") && fn.Name.Name != "skipf" {
				out = append(out, where+": servetest skips only through skipf, so every skip carries a marker")
			}

			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "skipf" {
				if len(call.Args) < 2 || !isMarkerIdent(call.Args[1]) {
					out = append(out, where+": skipf's marker must be one of the marker constants")
				}
			}

			return true
		})
	}

	return out
}

// checkBareSkips flags a Skip, Skipf or SkipNow call in a real-user test
// file: it prints no servetest marker, so the leg's skip check cannot see it.
// servetest.SkipInShort, SkipOtherLeg, ToolUnusable, RequireTool and Heavy
// skip with a marker.
func checkBareSkips(fset *token.FileSet, f *ast.File) []string {
	var out []string

	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}

		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && slices.Contains([]string{"Skip", "Skipf", "SkipNow"}, sel.Sel.Name) {
			pos := fset.Position(call.Pos())
			out = append(out, fmt.Sprintf("%s:%d: a real-user test skips only through servetest, so every skip carries a marker "+
				"(SkipInShort, ToolUnusable, RequireTool, Heavy, SkipOtherLeg)", pos.Filename, pos.Line))
		}

		return true
	})

	return out
}

func isMarkerIdent(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)

	return ok && strings.HasPrefix(id.Name, "marker")
}

// skipMarkerConsts maps each marker constant of f to its value.
func skipMarkerConsts(f *ast.File) map[string]string {
	out := map[string]string{}

	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}

		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}

			for i, name := range vs.Names {
				if i < len(vs.Values) && strings.HasPrefix(name.Name, "marker") {
					if v, ok := stringLit(vs.Values[i]); ok {
						out[name.Name] = v
					}
				}
			}
		}
	}

	return out
}

var markerValue = regexp.MustCompile(`^servetest-skip\(([a-z-]+)\)$`)

// checkMarkerSet wants the marker constants to be exactly the fixed markers.
func checkMarkerSet(markers map[string]string) []string {
	var got []string

	for name, v := range markers {
		m := markerValue.FindStringSubmatch(v)
		if m == nil {
			return []string{fmt.Sprintf("marker %s = %q, want servetest-skip(<reason>)", name, v)}
		}

		got = append(got, m[1])
	}

	slices.Sort(got)

	if !slices.Equal(got, fixedSkipMarkers()) {
		return []string{fmt.Sprintf("servetest skip markers %v, want exactly %v", got, fixedSkipMarkers())}
	}

	return nil
}

// TestRealUserLegsCatches proves each CI rule fails when it is broken: the
// real workflow passes, and every mutation of it is reported.
func TestRealUserLegsCatches(t *testing.T) {
	path := filepath.Join(repo(t).root, ciFile)
	legs := []string{"aws", "aws-state", "azure", "gcp", "other"}

	if p := checkRealUserCI(readCI(t, path), legs); len(p) > 0 {
		t.Fatalf("the real workflow fails: %v", p)
	}

	for name, tc := range map[string]struct {
		mutate func(wf *ciWorkflow)
		want   string
	}{
		"leg-missing": {func(wf *ciWorkflow) { setLegs(wf, []any{"aws", "azure", "gcp"}) }, "matrix legs"},
		"image-leg-missing": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) { j.Strategy.Matrix["leg"] = []any{"aws", "azure", "gcp"} })
		}, "matrix legs"},
		"terraform-leg-dropped": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) {
				editRunSteps(j, "TestTerraformLifecycle", func(st *ciStep) {
					st.If = strings.Replace(st.If, "matrix.leg == 'azure' || ", "", 1)
				})
			})
		}, "must run on the legs"},
		"image-job-missing": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) { j.Name = "Real-user" })
		}, "no job named \"Real-user image"},
		"image-job-not-in-gate": {func(wf *ciWorkflow) {
			editJob(wf, realUserGateName, func(j *ciJob) { j.Needs = ciList{"changes", "realuser"} })
		}, "must need realuser-image"},
		"image-job-no-image": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) { j.Needs = ciList{"changes", "build-vet"} })
		}, "\"Docker image\" and \"Engines image\" jobs"},
		"binary-waits-for-image": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) { j.Needs = append(j.Needs, "image") })
		}, "not wait for \"Docker image\""},
		"mode-in-other-job": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) {
				_, st := runStepOf(t, *wf, realUserImageName, "image.json")
				j.Steps = append(j.Steps, st)
			})
		}, "is not a step of this job"},
		"go-cache-on-prs": {func(wf *ciWorkflow) {
			editJob(wf, goCacheJobName, func(j *ciJob) { j.If = "${{ github.event_name == 'pull_request' }}" })
		}, "a job runs always"},
		"check-only-on-development": {func(wf *ciWorkflow) {
			editJob(wf, compatJobName, func(j *ciJob) { j.If = "${{ " + saveCondition + " }}" })
		}, "a job runs always"},
		"tests-not-run": {func(wf *ciWorkflow) {
			editJob(wf, "Contrib (server)", func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = strings.Replace(st.Run, "go test ", "go test -exec true ", 1) })
			})
		}, "with -exec"},
		"gate-needs": {func(wf *ciWorkflow) { editJob(wf, realUserGateName, func(j *ciJob) { j.Needs = ciList{"changes"} }) }, "must need"},
		"test-serve": {func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) { editRunSteps(j, "go test", func(st *ciStep) { st.Env = nil }) })
		}, "CLOUDEMU_SERVE=guards"},
		"one-mode": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) { editRunSteps(j, "go test", func(st *ciStep) { st.Env = nil }) })
		}, "only on the image step"},
		"runcheck-missing": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) { editRunSteps(j, "binary.json", func(st *ciStep) { st.Run = dropRuncheck(st.Run) }) })
		}, "and then, as a line of its own"},
		"runcheck-or-true": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) {
				editRunSteps(j, "image.json", func(st *ciStep) { st.Run = strings.TrimSpace(st.Run) + " || true\n" })
			})
		}, "lets a failure pass"},
		"skip-grep-not-last": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) {
				editRunSteps(j, "binary.json", func(st *ciStep) {
					st.Run = dropRuncheck(st.Run) + "! grep -h 'servetest-skip(' \"$RUNNER_TEMP/binary.json\" | grep -v other-leg\necho checked\n"
				})
			})
		}, "lets a failure pass"},
		"pipefail-off": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = strings.Replace(st.Run, "\n", "\nset +o pipefail\n", 1) })
			})
		}, "lets a failure pass"},
		"runcheck-other-file": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) {
				editRunSteps(j, "binary.json", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, `"realuser-binary/$CLOUDEMU_LEG" "$RUNNER_TEMP/binary.json"`,
						`"realuser-binary/$CLOUDEMU_LEG" "$RUNNER_TEMP/image.json"`, 1)
				})
			})
		}, "runcheck must read image.json"},
		"mode-filtered": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) {
				editRunSteps(j, "binary.json", func(st *ciStep) { st.Run = strings.Replace(st.Run, "-json", "-json -run TestCLI", 1) })
			})
		}, "must run every test"},
		"mode-short": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) {
				editRunSteps(j, "image.json", func(st *ciStep) { st.Run = strings.Replace(st.Run, "-json", "-json -short", 1) })
			})
		}, "must run every test"},
		"rows-key-unknown": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) {
				editRunSteps(j, "image.json", func(st *ciStep) { st.Run = strings.Replace(st.Run, "realuser-image/", "realuser-images/", 1) })
			})
		}, "has no minimum for realuser-images/aws"},
		"rows-leg-unchecked": {func(wf *ciWorkflow) {
			editJob(wf, nightlyJobName, func(j *ciJob) { editRunSteps(j, "TestServeLoad", func(st *ciStep) { st.If = "matrix.leg == 'aws'" }) })
		}, "lists nightly-race/other, which no CI step checks"},
		"kubectl-missing": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) {
				j.Steps = slices.DeleteFunc(j.Steps, func(st ciStep) bool { return strings.Contains(st.Run, "-tags kubectl") })
			})
		}, "0 realuser-kubectl steps"},
		"kubectl-oc-optional": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) {
				editRunSteps(j, "-tags kubectl", func(st *ciStep) { st.Env = map[string]string{"CLOUDEMU_REQUIRE_TOOLS": "kubectl"} })
			})
		}, "CLOUDEMU_REQUIRE_TOOLS=kubectl,oc"},
		"oci-not-on-image": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) {
				editRunSteps(j, "TestTerraformLifecycle", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, "other) fixture='k8s-core|oci-core'", "other) fixture='k8s-core'", 1)
				})
			})
		}, "fixtures \"k8s-core|oci-core\" on the other leg"},
		"json-kept-on-failure-only": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) {
				for i := range j.Steps {
					if strings.HasPrefix(j.Steps[i].Uses, "actions/upload-artifact") {
						j.Steps[i].If = "failure()"
					}
				}
			})
		}, "writes binary.json but no upload-artifact step with if: always()"},
		"terraform-json-not-kept": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) {
				j.Steps = slices.DeleteFunc(j.Steps, func(st ciStep) bool { return strings.HasPrefix(st.Uses, "actions/upload-artifact") })
			})
		}, "writes terraform.json"},
		"shell-without-e": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) { editRunSteps(j, "binary.json", func(st *ciStep) { st.Shell = "bash {0}" }) })
		}, "default shell"},
		"contrib-server-report-only": {func(wf *ciWorkflow) {
			editJob(wf, "Contrib (server)", func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run += " || echo advisory" })
			})
		}, "report-only"},
		"binary-step-off": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) { editRunSteps(j, "binary.json", func(st *ciStep) { st.If = "false" }) })
		}, "runs a check only if \"false\""},
		"compat-job-off": {func(wf *ciWorkflow) {
			editJob(wf, compatJobName, func(j *ciJob) { j.If = "false" })
		}, "job \"Compat matrix\" runs only if \"false\""},
		"contrib-server-continue": {func(wf *ciWorkflow) {
			editJob(wf, "Contrib (server)", func(j *ciJob) { editRunSteps(j, "go test", func(st *ciStep) { st.ContinueOnError = true }) })
		}, "report-only"},
		"lint-report-only": {func(wf *ciWorkflow) {
			editJob(wf, "Lint", func(j *ciJob) { editRunSteps(j, "--new-from-rev", func(st *ciStep) { st.Run += " || echo warn" }) })
		}, "must run exactly"},
		"lint-exit-zero": {func(wf *ciWorkflow) {
			editJob(wf, "Lint", func(j *ciJob) {
				editRunSteps(j, "--new-from-rev", func(st *ciStep) { st.Run = strings.Replace(st.Run, " ./...", " --issues-exit-code=0 ./...", 1) })
			})
		}, "must run exactly"},
		"lint-no-dead-code-run": {func(wf *ciWorkflow) {
			editJob(wf, "Lint", func(j *ciJob) {
				editRunSteps(j, "--enable-only=unused", func(st *ciStep) { st.Run = "true" })
			})
		}, "misses code that lost its last caller"},
		"lint-one-directory": {func(wf *ciWorkflow) {
			editJob(wf, "Lint", func(j *ciJob) {
				editRunSteps(j, "--new-from-rev", func(st *ciStep) { st.Run = strings.Replace(st.Run, " ./...", " ./server/...", 1) })
			})
		}, "must run exactly"},
		"lint-own-base": {func(wf *ciWorkflow) {
			editJob(wf, "Lint", func(j *ciJob) {
				editRunSteps(j, "--new-from-rev", func(st *ciStep) { st.Env = map[string]string{"BASE": "${{ github.head_ref }}"} })
			})
		}, "with BASE set to"},
		"lint-other-module": {func(wf *ciWorkflow) {
			editJob(wf, "Lint", func(j *ciJob) {
				editRunSteps(j, "--new-from-rev", func(st *ciStep) { st.WorkingDirectory = "examples" })
			})
		}, "must lint the root module"},
		"contrib-lint-old-code": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) {
				editRunSteps(j, "--new-from-rev", func(st *ciStep) { st.Run = strings.Replace(st.Run, "--new-from-rev", "--fast", 1) })
			})
		}, "must run exactly"},
		"format-continue": {func(wf *ciWorkflow) {
			editJob(wf, "Format", func(j *ciJob) { editRunSteps(j, "gofmt", func(st *ciStep) { st.ContinueOnError = true }) })
		}, "report-only"},
		"format-warns": {func(wf *ciWorkflow) {
			editJob(wf, "Format", func(j *ciJob) {
				editRunSteps(j, "gofmt", func(st *ciStep) { st.Run = strings.ReplaceAll(st.Run, "test -z", "echo") })
			})
		}, "gofmt -l lists"},
		"terraform-gate-needs": {func(wf *ciWorkflow) {
			editJob(wf, terraformGateName, func(j *ciJob) { j.Needs = ciList{"changes"} })
		}, "Contrib (terraform)\" must need"},
		"terraform-no-tofu": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) { j.Env = map[string]string{"CLOUDEMU_TF_LEG": "${{ matrix.leg }}"} })
		}, "CLOUDEMU_REQUIRE_TOOLS=tofu"},
		"terraform-cached": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = strings.ReplaceAll(st.Run, "-count=1 ", "") })
			})
		}, "go test -count=1"},
		"terraform-rows-unchecked": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) { editRunSteps(j, "go test", func(st *ciStep) { st.Run = dropRuncheck(st.Run) }) })
		}, "\"terraform lifecycle\" must run go test -json"},
		"terraform-no-json": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = strings.Replace(st.Run, " -json", "", 1) })
			})
		}, "must run go test -json"},
		"terraform-continue": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) { j.ContinueOnError = true })
		}, "continue-on-error"},
		"terraform-image-missing": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) {
				j.Steps = slices.DeleteFunc(j.Steps, func(st ciStep) bool { return strings.Contains(st.Run, "TestTerraformLifecycle") })
			})
		}, "0 realuser-terraform steps"},
		"terraform-image-fixture": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) {
				editRunSteps(j, "TestTerraformLifecycle", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, "other) fixture='k8s-core|oci-core'", "other) fixture='basic'", 1)
				})
			})
		}, "fixtures \"k8s-core|oci-core\""},
		"terraform-image-binary": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) { editRunSteps(j, "TestTerraformLifecycle", func(st *ciStep) { st.Env = nil }) })
		}, "with CLOUDEMU_IMAGE"},
		"engine-step-missing": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) {
				j.Steps = slices.DeleteFunc(j.Steps, func(st ciStep) bool { return st.WorkingDirectory == engineStepDir })
			})
		}, "0 realuser-engine steps"},
		"engine-step-every-leg": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) { editEngineStep(j, func(st *ciStep) { st.If = "" }) })
		}, "only in the other leg"},
		"engine-step-advisory": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) { editEngineStep(j, func(st *ciStep) { st.Run += " || echo advisory" }) })
		}, "lets a failure pass"},
		"engine-step-claims-binary": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) {
				editEngineStep(j, func(st *ciStep) { st.Env = map[string]string{"CLOUDEMU_BIN": "${{ runner.temp }}/bin/cloudemu"} })
			})
		}, "never read it"},
		"testcontainers-no-image": {func(wf *ciWorkflow) {
			editJob(wf, "Contrib (testcontainers)", func(j *ciJob) { j.Needs = ciList{"changes"} })
		}, "testcontainers"},
		"terraform-no-oci": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) { j.Strategy.Matrix["leg"] = []any{"aws-serve", "azure", "gcp", "k8s"} })
		}, "has no oci leg"},
		"terraform-no-aws": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) { j.Strategy.Matrix["leg"] = []any{"awsx", "azure", "gcp", "k8s", "oci"} })
		}, "has no aws leg"},
		"half-of-a-leg-missing": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) {
				j.Strategy.Matrix["leg"] = []any{"aws-inprocess-1", "aws-inprocess-2", "aws-serve-1", "aws-serve-2", "azure-1", "gcp", "k8s", "oci"}
			})
		}, "but not both halves of azure"},
		"rows-left-out-unseen": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) {
				editRunSteps(j, "realuser-binary/", func(st *ciStep) { st.Run = strings.Replace(st.Run, `runcheck -skip "$SKIP"`, "runcheck", 1) })
			})
		}, "must give go test and runcheck the same"},
		"rows-left-out-always": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) {
				editRunSteps(j, "realuser-binary/", func(st *ciStep) {
					st.Env = maps.Clone(st.Env)
					st.Env["SKIP"] = "TestServeStateRoundTrip"
				})
			})
		}, "only with SKIP from the selection"},
		"rows-left-out-on-the-image": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) {
				editRunSteps(j, "realuser-image/", func(st *ciStep) {
					st.Env = maps.Clone(st.Env)
					st.Env["SKIP"] = "${{ needs.changes.outputs.skip_rows }}"
					st.Run = strings.NewReplacer("-timeout 20m ./cmd", `-timeout 20m -skip "$SKIP" ./cmd`, "runcheck -rows", `runcheck -skip "$SKIP" -rows`).Replace(st.Run)
				})
			})
		}, "only with SKIP from the selection"},
		"fixtures-left-out-by-the-rows": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) {
					st.Env = map[string]string{"SKIP": "${{ needs.changes.outputs.skip_rows }}"}
				})
			})
		}, "only with SKIP from the selection"},
		"no-dispatch": {func(wf *ciWorkflow) { delete(wf.On, "workflow_dispatch") }, "run on workflow_dispatch"},
		"race-short-timeout": {func(wf *ciWorkflow) {
			editJob(wf, raceJobName, func(j *ciJob) {
				editRunSteps(j, nightlyRaceRun, func(st *ciStep) { st.Run = strings.Replace(st.Run, "-timeout 40m", "-timeout 20m", 1) })
			})
		}, nightlyRaceRun},
		"race-schedule-only": {func(wf *ciWorkflow) {
			editJob(wf, raceJobName, func(j *ciJob) {
				editRunSteps(j, nightlyRaceRun, func(st *ciStep) { st.Run = strings.Replace(st.Run, `= "workflow_dispatch"`, `= "x"`, 1) })
			})
		}, nightlyRaceRun},
		"race-runs-real-user": {func(wf *ciWorkflow) {
			editJob(wf, raceJobName, func(j *ciJob) { editRunSteps(j, nightlyRaceRun, func(st *ciStep) { st.Env = nil }) })
		}, nightlyRaceRun},
		"nightly-missing": {func(wf *ciWorkflow) {
			editJob(wf, nightlyJobName, func(j *ciJob) { j.Name = "Nightly" })
		}, "no job named \"Real-user nightly"},
		"nightly-on-prs": {func(wf *ciWorkflow) { editJob(wf, nightlyJobName, func(j *ciJob) { j.If = "${{ !cancelled() }}" }) }, "only on schedule"},
		"nightly-every-3-hours": {func(wf *ciWorkflow) {
			editJob(wf, nightlyJobName, func(j *ciJob) { j.If = strings.Replace(j.If, ".schedule == '"+nightly+"'", "_name == 'schedule'", 1) })
		}, "only on schedule at night"},
		"nightly-legs": {func(wf *ciWorkflow) {
			editJob(wf, nightlyJobName, func(j *ciJob) { j.Strategy.Matrix["leg"] = []any{"aws"} })
		}, "nightly (${{ matrix.leg }})\" matrix legs"},
		"nightly-no-scale": {func(wf *ciWorkflow) {
			editJob(wf, nightlyJobName, func(j *ciJob) { j.Env = maps.Clone(j.Env); delete(j.Env, "CLOUDEMU_SCALE") })
		}, "CLOUDEMU_SCALE=1"},
		"nightly-no-image-job": {func(wf *ciWorkflow) { editJob(wf, nightlyJobName, func(j *ciJob) { j.Needs = ciList{"build-vet"} }) }, "must need the"},
		"nightly-docker-modes": {func(wf *ciWorkflow) {
			editJob(wf, nightlyJobName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Env = maps.Clone(st.Env); delete(st.Env, "CLOUDEMU_DOCKER_MODES") })
			})
		}, "CLOUDEMU_DOCKER_MODES=all, want one"},
		"nightly-race-uses-bin": {func(wf *ciWorkflow) {
			editJob(wf, nightlyJobName, func(j *ciJob) {
				editRunSteps(j, "TestServeLoad", func(st *ciStep) {
					st.Env = maps.Clone(st.Env)
					st.Env["CLOUDEMU_BIN"] = "/tmp/cloudemu"
				})
			})
		}, "race-built TestServeLoad"},
		"nightly-binary-filtered": {func(wf *ciWorkflow) {
			editJob(wf, nightlyJobName, func(j *ciJob) {
				for i := range j.Steps {
					if j.Steps[i].Env["CLOUDEMU_IMAGE"] == "" && j.Steps[i].Env["CLOUDEMU_BIN"] != "" {
						j.Steps[i].Run = strings.Replace(j.Steps[i].Run, "./cmd/cloudemu", "-run TestCLI ./cmd/cloudemu", 1)
					}
				}
			})
		}, "whole-package binary steps"},
		"engines-image-missing": {func(wf *ciWorkflow) {
			editJob(wf, enginesJobName, func(j *ciJob) {
				j.Steps = slices.DeleteFunc(j.Steps, func(st ciStep) bool { return st.With["file"] == enginesDockerfile })
			})
		}, "must build contrib/server/Dockerfile"},
		"image-without-engines": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) {
				j.Needs = slices.DeleteFunc(slices.Clone(j.Needs), func(n string) bool { return n == jobByName(*wf, enginesJobName) })
			})
		}, `"Docker image" and "Engines image" jobs`},
		"engines-image-cache": {func(wf *ciWorkflow) {
			editJob(wf, enginesJobName, func(j *ciJob) {
				for i := range j.Steps {
					if j.Steps[i].With["file"] == enginesDockerfile {
						j.Steps[i].With = maps.Clone(j.Steps[i].With)
						j.Steps[i].With["cache-from"] = "type=gha,scope=image"
					}
				}
			})
		}, "scope=engines"},
		"engines-env-missing": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Env = maps.Clone(st.Env); delete(st.Env, enginesImageEnv) })
			})
		}, "Real-user image (${{ matrix.leg }})\" step \"image mode\" must set CLOUDEMU_ENGINES_IMAGE"},
		"engines-env-by-leg": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) {
					if st.Env[enginesImageEnv] != "" {
						st.Env = maps.Clone(st.Env)
						st.Env[enginesImageEnv] = "${{ matrix.leg == 'other' && 'cloudemu-engines:ci' || '' }}"
					}
				})
			})
		}, "must set CLOUDEMU_ENGINES_IMAGE in every leg"},
		"engines-load-other-leg": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) {
				for i := range j.Steps {
					if strings.Contains(j.Steps[i].Run, enginesArtifact+".tar.gz") {
						j.Steps[i].If = "matrix.leg == 'other'"
					}
				}
			})
		}, "docker load it in every leg"},
		"nightly-engines-download-other-leg": {func(wf *ciWorkflow) {
			editJob(wf, nightlyJobName, func(j *ciJob) {
				for i := range j.Steps {
					if j.Steps[i].With["name"] == enginesArtifact {
						j.Steps[i].If = "matrix.leg == 'other'"
					}
				}
			})
		}, "Real-user nightly (${{ matrix.leg }})\" must download the cloudemu-engines-image artifact"},
		"nightly-engines-env-missing": {func(wf *ciWorkflow) {
			editJob(wf, nightlyJobName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Env = maps.Clone(st.Env); delete(st.Env, enginesImageEnv) })
			})
		}, "nightly (${{ matrix.leg }})\" step \"every round-trip mode on the image\" must set CLOUDEMU_ENGINES_IMAGE"},
		"classifier-engines-inputs": {func(wf *ciWorkflow) {
			editJob(wf, changesJobName, func(j *ciJob) {
				editRunSteps(j, "case", func(st *ciStep) { st.Run = strings.Replace(st.Run, "contrib/server/*|", "", 1) })
			})
		}, "build the engines image"},
		"classifier-docker-docs": {func(wf *ciWorkflow) {
			editJob(wf, changesJobName, func(j *ciJob) {
				editRunSteps(j, "case", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, "*.md) root=true", "README.md|docs/*.md) root=true", 1)
				})
			})
		}, "count every Markdown file as root"},
		"classifier-docs-only-md": {func(wf *ciWorkflow) {
			editJob(wf, changesJobName, func(j *ciJob) {
				editRunSteps(j, "case", func(st *ciStep) { st.Run = strings.Replace(st.Run, "*.md) root=true ;;", "*.md) ;;", 1) })
			})
		}, "in one *.md arm"},
		"lint-unpinned": {func(wf *ciWorkflow) {
			editJob(wf, "Lint", func(j *ciJob) {
				editRunSteps(j, "install.sh", func(st *ciStep) { st.Run = strings.Replace(st.Run, "/v2.16.0/install.sh", "/HEAD/install.sh", 1) })
			})
		}, "must install golangci-lint from"},
		"lint-no-pipefail": {func(wf *ciWorkflow) {
			editJob(wf, "Lint", func(j *ciJob) {
				editRunSteps(j, "install.sh", func(st *ciStep) { st.Run = strings.Replace(st.Run, "set -o pipefail", "", 1) })
			})
		}, `must run "set -o pipefail"`},
		"lint-no-curl-retry": {func(wf *ciWorkflow) {
			editJob(wf, "Lint", func(j *ciJob) {
				editRunSteps(j, "install.sh", func(st *ciStep) { st.Run = strings.Replace(st.Run, " --retry-all-errors", "", 1) })
			})
		}, "--retry-all-errors"},
		"lint-no-step-retry": {func(wf *ciWorkflow) {
			editJob(wf, "Lint", func(j *ciJob) {
				editRunSteps(j, "install.sh", func(st *ciStep) { st.Run = strings.Replace(st.Run, "for attempt in", "for try in", 1) })
			})
		}, `must run "for attempt in"`},
		"lint-two-versions": {func(wf *ciWorkflow) {
			editJob(wf, "Lint", func(j *ciJob) {
				editRunSteps(j, "install.sh", func(st *ciStep) { st.Run = strings.ReplaceAll(st.Run, "v2.16.0", "v2.15.0") })
			})
		}, "use versions [v2.15.0 v2.16.0]"},
		"ratchets-missing": {func(wf *ciWorkflow) { editJob(wf, ratchetJobName, func(j *ciJob) { j.Name = "Check" }) },
			"no job named \"Checks\""},
		"ratchets-guard-dropped": {func(wf *ciWorkflow) {
			editJob(wf, ratchetJobName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = strings.Replace(st.Run, "TestGuardGuardsOnlyGrow|", "", 1) })
			})
		}, "must run go test -count=1 -run"},
		"ratchets-shallow": {func(wf *ciWorkflow) {
			editJob(wf, ratchetJobName, func(j *ciJob) {
				for i := range j.Steps {
					j.Steps[i].With = nil
				}
			})
		}, "fetch-depth: 0"},
		"ratchets-no-base": {func(wf *ciWorkflow) {
			editJob(wf, ratchetJobName, func(j *ciJob) { editRunSteps(j, "go test", func(st *ciStep) { st.Env = nil }) })
		}, "with CLOUDEMU_RATCHET_BASE set"},
		"ratchets-own-branch": {func(wf *ciWorkflow) {
			editJob(wf, ratchetJobName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) {
					st.Env = map[string]string{envRatchetBase: "origin/${{ github.base_ref || github.ref_name }}"}
				})
			})
		}, "with CLOUDEMU_RATCHET_BASE set to " + ratchetBaseRef},
		"ratchets-release": {func(wf *ciWorkflow) {
			editJob(wf, ratchetJobName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) {
					st.Env = map[string]string{envRatchetBase: strings.Replace(ratchetBaseRef, "github.base_ref == 'master' && 'development' || ", "", 1)}
				})
			})
		}, "with CLOUDEMU_RATCHET_BASE set to " + ratchetBaseRef},
		"ratchets-docs-only": {func(wf *ciWorkflow) {
			editJob(wf, ratchetJobName, func(j *ciJob) { j.If = "needs.changes.outputs.root != 'false'" })
		}, "must run on every event"},
		"ratchets-continue": {func(wf *ciWorkflow) {
			editJob(wf, ratchetJobName, func(j *ciJob) { editRunSteps(j, "go test", func(st *ciStep) { st.ContinueOnError = true }) })
		}, "report-only"},
		"failed-tests-hidden": {func(wf *ciWorkflow) {
			editJob(wf, realUserLegName, func(j *ciJob) { j.Steps = slices.DeleteFunc(j.Steps, showsFailedTests) })
		}, "prints the failed tests"},
		"nightly-rows-unchecked": {func(wf *ciWorkflow) {
			editJob(wf, nightlyJobName, func(j *ciJob) { editRunSteps(j, "TestServeLoad", func(st *ciStep) { st.Run = dropRuncheck(st.Run) }) })
		}, "\"load rows on a race-built serve\" must run go test -json"},
	} {
		t.Run(name, func(t *testing.T) {
			wf := readCI(t, path)
			tc.mutate(&wf)

			if p := checkRealUserCI(wf, legs); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}

// dropRuncheck removes the runcheck line of a step script.
func dropRuncheck(run string) string {
	var keep []string

	for _, line := range strings.Split(run, "\n") {
		if !strings.Contains(line, "./internal/servetest/runcheck") {
			keep = append(keep, line)
		}
	}

	return strings.Join(keep, "\n")
}

// rootOf is the repository root, or "" (then reading a file fails).
func rootOf() string {
	root, err := servetest.RepoRoot()
	if err != nil {
		return ""
	}

	return root
}

func setLegs(wf *ciWorkflow, legs []any) {
	editJob(wf, realUserLegName, func(j *ciJob) { j.Strategy.Matrix["leg"] = legs })
}

func editJob(wf *ciWorkflow, name string, fn func(*ciJob)) {
	id := jobByName(*wf, name)
	j := wf.Jobs[id]
	fn(&j)
	wf.Jobs[id] = j
}

func editEngineStep(j *ciJob, fn func(*ciStep)) {
	for i := range j.Steps {
		if j.Steps[i].WorkingDirectory == engineStepDir {
			fn(&j.Steps[i])
		}
	}
}

func editRunSteps(j *ciJob, run string, fn func(*ciStep)) {
	for i := range j.Steps {
		if strings.Contains(j.Steps[i].Run, run) {
			fn(&j.Steps[i])
		}
	}
}

// TestSkipCallsCatches proves the skip scanner flags a bare Skip and a skipf
// call with a literal marker, and passes skipf with a marker constant.
func TestSkipCallsCatches(t *testing.T) {
	const src = `package servetest

const markerHeavy = "servetest-skip(heavy)"

func skipf(tb TB, marker, format string, args ...any) { tb.Skipf(marker+": "+format, args...) }

func good(tb TB) { skipf(tb, markerHeavy, "x") }

func bareSkip(tb TB) { tb.Skip("no marker") }

func literal(tb TB) { skipf(tb, "servetest-skip(heavy)", "x") }
`

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "fixture.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}

	got := checkSkipCalls(fset, f)
	if len(got) != 2 || !strings.Contains(got[0], "fixture.go:9") || !strings.Contains(got[1], "fixture.go:11") {
		t.Fatalf("problems = %v, want the bare Skip (line 9) and the literal marker (line 11)", got)
	}

	if p := checkMarkerSet(skipMarkerConsts(f)); len(p) != 1 {
		t.Fatalf("a marker set of only heavy = %v, want one problem", p)
	}

	if p := checkMarkerSet(map[string]string{"markerX": "skip(heavy)"}); len(p) != 1 {
		t.Fatalf("a marker without the prefix = %v, want one problem", p)
	}
}

// TestBareSkipsCatches proves a real-user test's bare Skip, Skipf or
// SkipNow is reported, and a skip through servetest is not.
func TestBareSkipsCatches(t *testing.T) {
	const src = `package main

func TestA(t *testing.T) {
	servetest.SkipInShort(t, "x")
	servetest.SkipOtherLeg(t, "x", "y")
	servetest.ToolUnusable(t, "proc", "x")
	if testing.Short() {
		t.Skip("bare")
	}
	t.Skipf("%s", "bare")
	t.SkipNow()
}
`

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "x_test.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}

	got := checkBareSkips(fset, f)
	if len(got) != 3 || !strings.Contains(got[0], "x_test.go:8") || !strings.Contains(got[1], "x_test.go:10") ||
		!strings.Contains(got[2], "x_test.go:11") {
		t.Fatalf("problems = %v, want the Skip (line 8), Skipf (line 10) and SkipNow (line 11)", got)
	}
}
