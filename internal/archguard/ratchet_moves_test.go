package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// siteHistory confirms, from the code of the base and of the checkout, that
// the site of one ratchet key is the site of another after a move or a
// rename. The keys alone only show that it could be.
type siteHistory interface {
	moved(from, to siteKey) bool
	renamed(from, to siteKey) bool
}

// historyFunc answers both questions with one function; the fixtures use it.
type historyFunc func(from, to string) bool

func (f historyFunc) moved(from, to siteKey) bool   { return f(from.place, to.place) }
func (f historyFunc) renamed(from, to siteKey) bool { return f(from.place, to.place) }

// siteKey is a ratchet key in its parts: the file or package directory, the
// declaration in it, and the field, variable or call in that declaration.
// Shorter keys leave the last parts empty.
type siteKey struct{ place, decl, member string }

func parseSiteKey(key string) siteKey {
	place := siteFile(key)
	rest := strings.TrimLeft(strings.TrimPrefix(key, place), ".:")

	sep := ":"
	if !strings.HasSuffix(place, ".go") {
		sep = "."
	}

	decl, member, _ := strings.Cut(rest, sep)

	return siteKey{place, decl, member}
}

// siteFile is the file of a ratchet key: the path of a path:Func key, a file
// key itself, and the package directory of a <dir>.<Type>.<field> or package
// directory key.
func siteFile(key string) string {
	if p, _, ok := strings.Cut(key, ":"); ok {
		return p
	}

	if strings.HasSuffix(key, ".go") {
		return key
	}

	slash := strings.LastIndex(key, "/") + 1
	pkg, _, _ := strings.Cut(key[slash:], ".")

	return key[:slash] + pkg
}

// isApproval reports whether l is an allow-class line: it approves a site
// that stays, where a debt or lock line names an issue that will remove it.
func isApproval(l debtLine) bool {
	return l.class == classBreak || slices.Contains(allowClasses(), l.class)
}

// payApproved calls pay for each new allow-class line of head whose site is a
// site of base after a move or a rename: the base line is gone from head, has
// the same class, and differs in one thing only: the directory (isMove), the
// declaration or its member (isRename). was confirms it in the code. Each
// base line pays for one head line.
func payApproved(base, head []debtLine, was siteHistory, pay func(from, to debtLine)) {
	if was == nil {
		return
	}

	id := func(l debtLine) string { return l.class + "\x00" + l.site }

	inBase, inHead := map[string]bool{}, map[string]bool{}
	for _, l := range base {
		inBase[id(l)] = true
	}

	for _, l := range head {
		inHead[id(l)] = true
	}

	gone := slices.DeleteFunc(slices.Clone(base), func(l debtLine) bool { return !isApproval(l) || inHead[id(l)] })

	for _, l := range head {
		if !isApproval(l) || inBase[id(l)] {
			continue
		}

		to := parseSiteKey(l.site)

		i := slices.IndexFunc(gone, func(g debtLine) bool {
			from := parseSiteKey(g.site)

			return g.class == l.class && (isMove(from, to) && was.moved(from, to) || isRename(from, to) && was.renamed(from, to))
		})
		if i < 0 {
			continue
		}

		pay(gone[i], l)

		gone = slices.Delete(gone, i, i+1)
	}
}

// isMove reports whether to is from in another file or package directory of
// the same layer. The declaration and the member stay.
func isMove(from, to siteKey) bool {
	return from.place != to.place && from.decl == to.decl && from.member == to.member &&
		strings.HasSuffix(from.place, ".go") == strings.HasSuffix(to.place, ".go") && layer(from.place) == layer(to.place)
}

// isRename reports whether to is from with a new name for its declaration or
// for its member, not both: with both changed it is another site. A member
// that names a call of another package stays in that package.
func isRename(from, to siteKey) bool {
	if from.place != to.place || from.decl == "" || to.decl == "" {
		return false
	}

	if from.decl != to.decl {
		return from.member == to.member
	}

	return from.member != "" && to.member != "" && callPkg(from.member) == callPkg(to.member)
}

// callPkg is the package of a <pkg>.<func> member, or "" for a plain name.
func callPkg(member string) string { return member[:max(strings.LastIndex(member, "."), 0)] }

// layer names the layer of a path, with the cloud under server/ and
// providers/. An approval gives a reason for one layer, so it does not follow
// code into another. services/ and internal/ count as one: both hold only
// code every cloud shares, under the same state rule.
func layer(place string) string {
	top, rest, _ := strings.Cut(place, "/")

	switch top {
	case "server", "providers":
		cloud, _, _ := strings.Cut(rest, "/")

		return top + "/" + cloud
	case "services", "internal":
		return "shared"
	default:
		return top
	}
}

// gitHistory is the siteHistory of a checkout compared with a base revision.
type gitHistory struct{ root, base string }

// moved reports whether the code of a site moved, so that approval does not
// pass to other code that has the same names: its file or package directory
// moved or got a new name, or its declaration alone went to another place.
func (h gitHistory) moved(from, to siteKey) bool {
	return h.placeMoved(from, to) || h.declMoved(from, to)
}

// declMoved reports whether a declaration left one file or package for
// another: the old place has it no more and the new one did not have it on
// the base. A package declares a name once, so in another file of the package
// it is the same declaration; in another package its code must be the same.
func (h gitHistory) declMoved(from, to siteKey) bool {
	old, now := declared(h.basePkg(from.place), from.decl), declared(h.headPkg(to.place), to.decl)
	if old == nil || now == nil || declared(h.headPkg(from.place), from.decl) != nil || declared(h.basePkg(to.place), to.decl) != nil {
		return false
	}

	return strings.HasSuffix(from.place, ".go") && path.Dir(from.place) == path.Dir(to.place) || code(old) == code(now)
}

// code renders a declaration without its comments and layout.
func code(n ast.Node) string {
	fset := token.NewFileSet()

	switch d := n.(type) {
	case *ast.TypeSpec:
		return render(fset, d.Type)
	case *ast.FuncDecl:
		return render(fset, &ast.FuncLit{Type: d.Type, Body: d.Body})
	default:
		return ""
	}
}

// placeMoved reports whether a file or package directory moved: from is gone
// from the checkout, the base does not have to yet, and git sees the file of
// the site as a rename of the old one.
func (h gitHistory) placeMoved(from, to siteKey) bool {
	if len(h.headFiles(from.place)) > 0 || h.git("cat-file", "-e", h.base+":"+to.place) == nil {
		return false
	}

	out, err := h.output("diff", "-M50%", "--diff-filter=R", "--name-status", "-z", h.base, "--", from.place, to.place)
	if err != nil {
		return false
	}

	renames := map[string]string{}
	for f := strings.Split(out, "\x00"); len(f) >= 3; f = f[3:] {
		renames[f[1]] = f[2]
	}

	switch old, now := h.basePkg(from.place), h.headPkg(to.place); {
	case strings.HasSuffix(from.place, ".go"):
		return renames[from.place] == to.place
	case from.decl == "":
		return len(old.files) > 0 && !slices.ContainsFunc(slices.Collect(maps.Keys(old.files)), func(f string) bool {
			return path.Dir(renames[f]) != to.place
		})
	default:
		file := old.typeFile[from.decl]

		return file != "" && renames[file] == now.typeFile[to.decl]
	}
}

// renamed reports whether a declaration or its member has a new name: the old
// name is gone from the checkout and the new one was not on the base. A
// renamed field keeps its type.
func (h gitHistory) renamed(from, to siteKey) bool {
	old, now := h.basePkg(from.place), h.headPkg(from.place)

	if from.decl != to.decl {
		return declared(old, from.decl) != nil && declared(now, from.decl) == nil &&
			declared(now, to.decl) != nil && declared(old, to.decl) == nil
	}

	was, is := members(old, from.decl), members(now, to.decl)
	oldName, newName := path.Base(from.member), path.Base(to.member)
	typ, had := was[oldName]
	newTyp, has := is[newName]
	_, stays := is[oldName]
	_, known := was[newName]

	return had && has && !stays && !known && typ == newTyp
}

// declared returns the type or the function (F or Type.Method) p declares
// under name, or nil.
func declared(p *goPkg, name string) ast.Node {
	if ts, ok := p.types[name]; ok {
		return ts
	}

	if fn, ok := p.funcs[name]; ok {
		return fn
	}

	recv, method, _ := strings.Cut(name, ".")
	if fn, ok := p.methods[recv][method]; ok {
		return fn
	}

	return nil
}

// members maps the fields of a struct to their types, and the names and
// <pkg>.<name> selectors a function uses to "".
func members(p *goPkg, decl string) map[string]string {
	out := map[string]string{}

	switch d := declared(p, decl).(type) {
	case *ast.TypeSpec:
		for _, f := range fields(p.structType(decl)) {
			out[f.name] = render(p.fset, f.typ)
		}
	case *ast.FuncDecl:
		ast.Inspect(d, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.Ident:
				out[n.Name] = ""
			case *ast.SelectorExpr:
				if x, ok := n.X.(*ast.Ident); ok {
					out[x.Name+"."+n.Sel.Name] = ""
				}
			}

			return true
		})
	}

	return out
}

// basePkg and headPkg parse the non-test files of a file or package
// directory at the base and in the checkout. A file that does not parse is
// left out: then nothing is confirmed.
func (h gitHistory) basePkg(place string) *goPkg {
	out, _ := h.output("ls-tree", "--name-only", "-z", h.base, "--", treePath(place))

	files := map[string]string{}

	for _, f := range strings.Split(out, "\x00") {
		if isProdGo(f) {
			files[f], _ = h.output("show", h.base+":"+f)
		}
	}

	return parsePkg(place, files)
}

func (h gitHistory) headPkg(place string) *goPkg {
	files := map[string]string{}

	for _, f := range h.headFiles(place) {
		if isProdGo(f) {
			b, _ := os.ReadFile(filepath.Join(h.root, filepath.FromSlash(f)))
			files[f] = string(b)
		}
	}

	return parsePkg(place, files)
}

// headFiles lists the Go files of a place in the checkout.
func (h gitHistory) headFiles(place string) []string {
	pattern := place
	if !strings.HasSuffix(place, ".go") {
		pattern += "/*.go"
	}

	found, _ := filepath.Glob(filepath.Join(h.root, filepath.FromSlash(pattern)))
	out := make([]string, 0, len(found))

	for _, f := range found {
		if rel, err := filepath.Rel(h.root, f); err == nil {
			out = append(out, filepath.ToSlash(rel))
		}
	}

	return out
}

func treePath(place string) string {
	if strings.HasSuffix(place, ".go") {
		return place
	}

	return place + "/"
}

func parsePkg(place string, src map[string]string) *goPkg {
	fset, files := token.NewFileSet(), map[string]*ast.File{}

	for name, text := range src {
		if f, err := parser.ParseFile(fset, name, text, parser.SkipObjectResolution); err == nil {
			files[name] = f
		}
	}

	return newGoPkg(fset, place, files)
}

func (h gitHistory) git(args ...string) error {
	_, err := h.output(args...)

	return err
}

func (h gitHistory) output(args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", h.root}, args...)...).Output()

	return string(out), err
}

func TestParseSiteKey(t *testing.T) {
	for key, want := range map[string]siteKey{
		"server/aws/x.Handler.mu":            {"server/aws/x", "Handler", "mu"},
		"server/aws/x/h.go:New:cache":        {"server/aws/x/h.go", "New", "cache"},
		"server/aws/x/h.go:T.M:snapshot.New": {"server/aws/x/h.go", "T.M", "snapshot.New"},
		"server/aws/x/h.go:New":              {"server/aws/x/h.go", "New", ""},
		"server/aws/x/h.go":                  {"server/aws/x/h.go", "", ""},
		"server/aws/x":                       {"server/aws/x", "", ""},
		"aws:lock":                           {"aws", "lock", ""},
	} {
		if got := parseSiteKey(key); got != want {
			t.Errorf("parseSiteKey(%s) = %+v, want %+v", key, got, want)
		}
	}
}

// TestRatchetsFollowMovedPackage proves an allow-class line passes when its
// package or file moved inside its layer or got a new name, and fails when it
// is a copy (the old line or the old place is still there), when it moved to
// another layer or cloud, when it changed its class or its site, when the new
// place was already on the base, and when one base line would pay for two.
func TestRatchetsFollowMovedPackage(t *testing.T) {
	const (
		field = "services/a/math.Eval.memo\tbuilding-block\t-\treason\n"
		fn    = "server/aws/x/one/h.go:New\tprocess\t-\treason\n"
	)

	for name, tc := range map[string]struct {
		base, head string
		stays      string // a place of the base that the head still has
		onBase     string // a new place that the base already has
		want       []string
	}{
		"moved-package": {base: field, head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n"},
		"moved-file":    {base: fn, head: "server/aws/y/one/h.go:New\tprocess\t-\treason\n"},
		"other-cloud": {base: fn, head: "server/gcp/x/one/h.go:New\tprocess\t-\treason\n",
			want: []string{"server/gcp/x/one/h.go:New"}},
		"into-the-server": {base: "internal/settle.Set.m\tbuilding-block\t-\treason\n",
			head: "server/aws/settle.Set.m\tbuilding-block\t-\treason\n", want: []string{"server/aws/settle.Set.m"}},
		"copy": {base: field, head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n" + field, stays: "services/a/math",
			want: []string{"internal/a/math.Eval.memo"}},
		"line-gone-package-stays": {base: field, head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n", stays: "services/a/math",
			want: []string{"internal/a/math.Eval.memo"}},
		"into-existing-package": {base: field, head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n", onBase: "internal/a/math",
			want: []string{"internal/a/math.Eval.memo"}},
		"other-class": {base: field, head: "internal/a/math.Eval.memo\tprocess\t-\treason\n", want: []string{"internal/a/math.Eval.memo"}},
		"to-debt":     {base: field, head: "internal/a/math.Eval.memo\tdebt\tA1\tWS-1\n", want: []string{"internal/a/math.Eval.memo"}},
		"from-debt": {base: "services/a/math.Eval.memo\tdebt\tA1\tWS-1\n", head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n",
			want: []string{"internal/a/math.Eval.memo"}},
		"other-field":     {base: field, head: "internal/a/math.Eval.more\tbuilding-block\t-\treason\n", want: []string{"internal/a/math.Eval.more"}},
		"renamed-package": {base: field, head: "internal/a/calc.Eval.memo\tbuilding-block\t-\treason\n"},
		"renamed-file":    {base: fn, head: "server/aws/x/one/i.go:New\tprocess\t-\treason\n"},
		"file-to-package": {base: "server/aws/x/h.go\tprocess\t-\treason\n", head: "server/aws/x\tprocess\t-\treason\n",
			want: []string{"server/aws/x"}},
		"higher-count": {base: fn, head: "server/aws/y/one/h.go:New\tprocess\t-\treason\t2\n",
			want: []string{"server/aws/y/one/h.go:New"}},
		"moved-and-new-field": {base: field, head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n" +
			"internal/a/math.Eval.more\tbuilding-block\t-\treason\n", want: []string{"internal/a/math.Eval.more"}},
		"one-line-pays-once": {base: field, head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n" +
			"internal/b/math.Eval.memo\tbuilding-block\t-\treason\n", want: []string{"internal/b/math.Eval.memo"}},
	} {
		t.Run(name, func(t *testing.T) {
			was := historyFunc(func(from, to string) bool { return from != tc.stays && to != tc.onBase })
			checkGrown(t, tc.base, tc.head, was, tc.want)
		})
	}
}

// TestApprovalPaysOnlyForItsSite proves an allow-class line pays only for its
// own site under a new name: another type's field, another field of another
// type, a second line, or a call of another package needs the owner.
func TestApprovalPaysOnlyForItsSite(t *testing.T) {
	const base = "server/kit.App.busy\tprocess\t-\treason\nserver/kit.App.done\tprocess\t-\treason\n" +
		"server/kit/kit.go:New:snapshot.New\tprocess\t-\treason\n"

	for name, tc := range map[string]struct {
		head string
		want []string
	}{
		"removed":       {"server/kit.App.busy\tprocess\t-\treason\n", nil},
		"field-renamed": {strings.Replace(base, "App.done", "App.ended", 1), nil},
		"type-renamed":  {strings.ReplaceAll(base, "kit.App.", "kit.Core."), nil},
		"call-renamed":  {strings.Replace(base, "snapshot.New", "snapshot.NewGate", 1), nil},
		"func-renamed":  {strings.Replace(base, "go:New:", "go:Open:", 1), nil},
		"unrelated-type": {"server/kit.App.busy\tprocess\t-\treason\nserver/kit.Extra.cache\tprocess\t-\treason\n",
			[]string{"server/kit.Extra.cache"}},
		"two-dropped-one-unrelated": {"server/kit.Extra.cache\tprocess\t-\treason\n", []string{"server/kit.Extra.cache"}},
		"one-pays-once": {"server/kit.App.busy\tprocess\t-\treason\nserver/kit.App.ended\tprocess\t-\treason\n" +
			"server/kit.App.over\tprocess\t-\treason\n", []string{"server/kit.App.over"}},
		"other-call": {strings.Replace(base, "snapshot.New", "timetravel.New", 1), []string{"server/kit/kit.go:New:timetravel.New"}},
	} {
		t.Run(name, func(t *testing.T) {
			checkGrown(t, base, tc.head, historyFunc(func(string, string) bool { return true }), tc.want)
		})
	}
}

// checkGrown wants exactly the sites of want to be new lines of head.
func checkGrown(t *testing.T, base, head string, was siteHistory, want []string) {
	t.Helper()

	got, err := shrinkViolations(shrinkFile{"r.txt", ratchetDebts}, ratchetRev{"base", base, ""}, ratchetRev{"head", head, ""}, was)
	if err != nil {
		t.Fatal(err)
	}

	var sites []string
	for _, l := range got {
		sites = append(sites, l.site)
	}

	if !slices.Equal(sites, want) {
		t.Fatalf("new lines = %v, want %v", sites, want)
	}
}

// scratchRepo is a git repository in a temporary directory.
type scratchRepo struct {
	t    *testing.T
	root string
}

func newScratchRepo(t *testing.T, files map[string]string) scratchRepo {
	t.Helper()

	r := scratchRepo{t, t.TempDir()}
	r.git("init", "-q")
	r.write(files)
	r.commit("base")

	return r
}

func (r scratchRepo) git(args ...string) {
	r.t.Helper()

	args = append([]string{"-C", r.root, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		r.t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// write writes files and adds them to the index.
func (r scratchRepo) write(files map[string]string) {
	r.t.Helper()

	for _, name := range slices.Sorted(maps.Keys(files)) {
		full := filepath.Join(r.root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil { //nolint:gosec // a test directory
			r.t.Fatal(err)
		}

		if err := os.WriteFile(full, []byte(files[name]), 0o600); err != nil {
			r.t.Fatal(err)
		}

		r.git("add", name)
	}
}

// move is git mv, with the directory above to made first.
func (r scratchRepo) move(from, to string) {
	r.t.Helper()

	if err := os.MkdirAll(filepath.Dir(filepath.Join(r.root, filepath.FromSlash(to))), 0o755); err != nil { //nolint:gosec // a test directory
		r.t.Fatal(err)
	}

	r.git("mv", from, to)
}

func (r scratchRepo) commit(msg string) { r.git("commit", "-q", "-m", msg) }

const (
	evalSrc = "package math\n\n// Eval keeps what it computed.\ntype Eval struct {\n\tmemo map[string]float64\n\tseen int\n}\n\n" +
		"// New returns an empty Eval.\nfunc New() *Eval { return &Eval{memo: map[string]float64{}} }\n\n" +
		"// Put stores a result.\nfunc (e *Eval) Put(k string, v float64) { e.memo[k] = v; e.seen++ }\n"
	otherSrc = "package math\n\n// Eval is other code with the same names.\ntype Eval struct{ memo []byte }\n\n" +
		"// Grow appends to a buffer that has nothing to do with results.\nfunc (e *Eval) Grow(b ...byte) { e.memo = append(e.memo, b...) }\n"
)

// TestMovedSince proves a site counts as moved only when its old place is
// gone from the checkout, its new place was not on the base and the code is
// the same: git sees the file as a rename, edits included, or the declaration
// went to another file of its package or, unchanged, to another package.
func TestMovedSince(t *testing.T) {
	r := newScratchRepo(t, map[string]string{
		"old/math/eval.go": evalSrc, "old/math/doc.go": "// Package math evaluates.\npackage math\n",
		"old/kept/eval.go": evalSrc, "new/kept/eval.go": evalSrc,
		"old/swap/eval.go": evalSrc, "old/edit/eval.go": evalSrc,
		"split/all.go": evalSrc, "full/keep.go": "package full\n", "small/eval.go": evalSrc, "small/doc.go": "package math\n",
		"name/eval.go": evalSrc,
	})

	r.move("old/math", "new/math")
	r.move("old/edit", "new/edit")
	r.move("name/eval.go", "name/evaluate.go")
	r.write(map[string]string{
		"new/copy/eval.go": evalSrc, "new/swap/eval.go": otherSrc,
		"new/edit/eval.go": strings.Replace(evalSrc, "package math\n", "package math\n\n// limit is new.\nconst limit = 9\n", 1),
	})
	r.git("rm", "-q", "old/swap/eval.go", "small/eval.go")

	head, put, _ := strings.Cut(evalSrc, "// Put stores a result.\n")
	r.write(map[string]string{
		"split/all.go": head, "split/put.go": "package math\n\n// Put is on its own now.\n" + strings.Replace(put, "e.seen++", "e.seen += 2", 1),
		"full/keep.go": strings.Replace(evalSrc, "package math", "package full", 1),
	})

	h := gitHistory{r.root, "HEAD"}

	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"old/math.Eval.memo", "new/math.Eval.memo", true},
		{"old/math/eval.go:New", "new/math/eval.go:New", true},
		{"old/math", "new/math", true},
		{"old/edit.Eval.memo", "new/edit.Eval.memo", true},                // moved and edited
		{"old/kept.Eval.memo", "new/copy.Eval.memo", false},               // the old package is still there
		{"old/kept/eval.go:New", "new/copy/eval.go:New", false},           // so is the old file
		{"old/math.Eval.memo", "new/kept.Eval.memo", false},               // the new package was on the base
		{"old/swap.Eval.memo", "new/swap.Eval.memo", false},               // other code with the same names
		{"old/swap/eval.go:Eval.Put", "new/swap/eval.go:Eval.Put", false}, // so is this file
		{"old/swap", "new/swap", false},
		{"name/eval.go:New", "name/evaluate.go:New", true},            // the file got a new name
		{"split/all.go:Eval.Put", "split/put.go:Eval.Put", true},      // a function went to a new file of its package
		{"split/all.go:New", "split/put.go:New", false},               // this one stayed
		{"small.Eval.memo", "full.Eval.memo", true},                   // the same type in a package that was there
		{"old/swap.Eval.memo", "full.Eval.memo", true},                // its code moved as well
		{"old/swap/eval.go:Eval.Put", "split/put.go:Eval.Put", false}, // the code changed on the way
	} {
		if got := h.moved(parseSiteKey(tc.from), parseSiteKey(tc.to)); got != tc.want {
			t.Errorf("moved(%s, %s) = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
}

// TestRenamedSince proves a type, function, field or call counts as renamed
// only when the old name is gone, the new one was not on the base and a field
// keeps its type.
func TestRenamedSince(t *testing.T) {
	r := newScratchRepo(t, map[string]string{
		"p/a.go": "package p\n\ntype App struct {\n\tbusy map[string]int\n\tdone chan int\n\tfull bool\n}\n\ntype Set struct{ mu int }\n\n" +
			"func New() { snap.New(); seen := 0; _ = seen }\n\nfunc Open() {}\n",
	})

	r.write(map[string]string{
		"p/a.go": "package p\n\ntype App struct {\n\tactive map[string]int\n\tended bool\n\tfull bool\n}\n\ntype Pool struct{ mu int }\n\n" +
			"type Extra struct{ mu int }\n\nfunc New() { snap.NewGate(); count := 0; _ = count }\n\nfunc Dial() {}\n",
	})

	h := gitHistory{r.root, "HEAD"}

	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"p.App.busy", "p.App.active", true},
		{"p.App.done", "p.App.ended", false},  // another type
		{"p.App.full", "p.App.active", false}, // full is still there
		{"p.Set.mu", "p.Pool.mu", true},
		{"p.App.mu", "p.Extra.mu", false}, // App is still there
		{"p.Gone.mu", "p.Extra.mu", false},
		{"p/a.go:Open", "p/a.go:Dial", true},
		{"p/a.go:New", "p/a.go:Dial", false},
		{"p/a.go:New:seen", "p/a.go:New:count", true},
		{"p/a.go:New:snap.New", "p/a.go:New:snap.NewGate", true},
		{"p/a.go:New:x/snap.New", "p/a.go:New:x/snap.NewGate", true},
		{"p/a.go:New:snap.Old", "p/a.go:New:snap.NewGate", false},
	} {
		if got := h.renamed(parseSiteKey(tc.from), parseSiteKey(tc.to)); got != tc.want {
			t.Errorf("renamed(%s, %s) = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
}
