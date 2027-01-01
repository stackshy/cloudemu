package armtemplate

import "strings"

// addImplicitDeps adds the dependencies ARM infers: a reference() or list*()
// call in a resource whose first argument names, or is the resourceId of,
// another resource in the template makes the resource depend on it. Targets
// that are not template resources (or cannot be evaluated here) add nothing.
func (s *Session) addImplicitDeps(r *Resource, all []*Resource) {
	s.c.frames = r.frames

	for k, v := range r.raw {
		if k == keyResources || k == keyDependsOn {
			continue
		}

		s.collectRefs(v, func(target string) {
			for _, o := range all {
				if o != r && matchesDep(o, target) {
					r.deps = append(r.deps, o.ID)
				}
			}
		})
	}
}

// collectRefs calls found with the evaluated first argument of every
// reference() and list*() call in the expressions nested in v.
func (s *Session) collectRefs(v any, found func(string)) {
	switch t := v.(type) {
	case string:
		body, ok := isExpression(t)
		if !ok {
			return
		}

		if n, err := parseExpr(body); err == nil {
			s.walkRefs(n, found)
		}
	case []any:
		for _, e := range t {
			s.collectRefs(e, found)
		}
	case map[string]any:
		for _, e := range t {
			s.collectRefs(e, found)
		}
	}
}

func (s *Session) walkRefs(n *node, found func(string)) {
	if n == nil {
		return
	}

	if n.kind == nodeCall && len(n.args) > 0 {
		name := strings.ToLower(n.str)
		if name == "reference" || name == "references" || strings.HasPrefix(name, "list") {
			if v, err := s.c.eval(n.args[0]); err == nil {
				found(toStr(v))
			}
		}
	}

	for _, a := range n.args {
		s.walkRefs(a, found)
	}

	s.walkRefs(n.base, found)
	s.walkRefs(n.idx, found)
}
