package archguard

import (
	"go/ast"
	"maps"
	"slices"
	"testing"
)

const monitoringDriver = modulePath + "/services/monitoring/driver"

// TestGuardMetricsThroughStore keeps metric series in
// internal/monitoring/metricstore, which bounds them by the cloud's retention.
// No package variable under providers/** and no struct field that a Mock keeps,
// directly or through its other types, is a map, slice or memstore of
// driver.MetricDatum. A package that implements PutMetricData has a stricter
// rule: every struct counts, and so does a local struct of only times and
// float64s, which is a datapoint under another name. Lines are
// <pkg>.<Type>.<field> or <pkg>.<var>.
func TestGuardMetricsThroughStore(t *testing.T) {
	s := repo(t)
	checkRatchet(t, "metrics_store", metricBufferSites(s.packages(t, prodFiles(s.files, []string{"providers/"}))))
}

func TestMetricsThroughStoreFixtures(t *testing.T) {
	pkgFixtures(t, "metricsstore", metricBufferSites)
}

func metricBufferSites(pkgs []*goPkg) []site {
	var out []site

	for _, p := range pkgs {
		b := metricBuffers{p: p, points: map[string]bool{}}
		checked := keptTypes(p)

		if putsMetrics(p) {
			for name := range p.types {
				b.points[name] = isDatapoint(p.file(name), p.structType(name))
				checked[name] = true
			}
		}

		for _, name := range slices.Sorted(maps.Keys(checked)) {
			for _, f := range fields(p.structType(name)) {
				if b.holds(p.file(name), f.typ, false) {
					out = append(out, site{key: p.dir + "." + name + "." + f.name, pos: p.pos(f.node)})
				}
			}
		}

		for _, rel := range slices.Sorted(maps.Keys(p.files)) {
			out = append(out, b.vars(p.files[rel])...)
		}
	}

	return out
}

// metricBuffers finds collections of datapoints in one package. points are its
// own datapoint types.
type metricBuffers struct {
	p      *goPkg
	points map[string]bool
}

// vars returns the package variables of f that hold datapoints.
func (b metricBuffers) vars(f *ast.File) []site {
	var out []site

	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}

		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || vs.Type == nil || !b.holds(f, vs.Type, false) {
				continue
			}

			for _, n := range vs.Names {
				out = append(out, site{key: b.p.dir + "." + n.Name, pos: b.p.pos(n)})
			}
		}
	}

	return out
}

// holds reports whether typ, used in file f, is a collection with datapoints
// at any depth. in says that a collection was already entered: a single
// datapoint is no buffer.
func (b metricBuffers) holds(f *ast.File, typ ast.Expr, in bool) bool {
	if elem, ok := isMemstore(f, typ); ok {
		return b.holds(f, elem, true)
	}

	switch x := derefType(typ).(type) {
	case *ast.MapType:
		return b.holds(f, x.Value, true)
	case *ast.ArrayType:
		return b.holds(f, x.Elt, true)
	case *ast.Ident:
		if ts, ok := b.p.types[x.Name]; ok && b.p.structType(x.Name) == nil && !isSelfNamed(ts) {
			return b.holds(b.p.file(x.Name), ts.Type, in) // a named collection
		}

		return in && b.points[x.Name]
	case *ast.SelectorExpr:
		sel, ok := isPkgSel(x, importName(f, monitoringDriver))

		return in && ok && sel == "MetricDatum"
	}

	return false
}

// isSelfNamed reports a type whose definition is one collection of itself,
// which would not end.
func isSelfNamed(ts *ast.TypeSpec) bool {
	self := false

	ast.Inspect(ts.Type, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == ts.Name.Name {
			self = true
		}

		return true
	})

	return self
}

// keptTypes are the types of p that its Mock holds, itself included. Any other
// struct lives for one call, like a batch that is built and sent.
func keptTypes(p *goPkg) map[string]bool {
	kept := map[string]bool{}

	var keep func(name string)

	keep = func(name string) {
		ts, ok := p.types[name]
		if !ok || kept[name] {
			return
		}

		kept[name] = true

		ast.Inspect(ts.Type, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				keep(id.Name)
			}

			return true
		})
	}

	keep("Mock")

	return kept
}

// putsMetrics reports whether p implements the monitoring driver's write.
func putsMetrics(p *goPkg) bool {
	for _, ms := range p.methods {
		if ms["PutMetricData"] != nil {
			return true
		}
	}

	return false
}

// isDatapoint reports whether st has only times and float64s, at least one of
// each.
func isDatapoint(f *ast.File, st *ast.StructType) bool {
	var times, values int

	fs := fields(st)
	for _, fd := range fs {
		if id, ok := fd.typ.(*ast.Ident); ok && id.Name == "float64" {
			values++
		}

		if sel, ok := isPkgSel(fd.typ, importName(f, "time")); ok && sel == "Time" {
			times++
		}
	}

	return times > 0 && values > 0 && times+values == len(fs)
}
