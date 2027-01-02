package armtemplate

import (
	"encoding/json"
	"hash/fnv"
	"sort"
	"strconv"
	"strings"
)

// Template is a parsed ARM deployment template.
type Template struct {
	raw       map[string]any
	paramDefs map[string]map[string]any
	varDefs   map[string]any
	varCopies map[string]copyVariable
	resources []any
	outputs   map[string]any
}

// Parse decodes and structurally validates a template document. The template
// must carry $schema, contentVersion and a resources array, as real ARM
// requires.
func Parse(data []byte) (*Template, error) {
	v, err := decodeJSON(data)
	if err != nil {
		return nil, invalid("The template is not valid JSON: " + err.Error())
	}

	raw, ok := v.(map[string]any)
	if !ok {
		return nil, invalid("The template must be a JSON object.")
	}

	if reqErr := checkRequired(raw); reqErr != nil {
		return nil, reqErr
	}

	t := &Template{raw: raw, varDefs: map[string]any{}, varCopies: map[string]copyVariable{}}

	if paramErr := t.parseParameters(raw); paramErr != nil {
		return nil, paramErr
	}

	if varErr := t.parseVariables(raw); varErr != nil {
		return nil, varErr
	}

	t.resources, _ = raw["resources"].([]any)
	t.outputs, _ = raw["outputs"].(map[string]any)

	return t, nil
}

// checkRequired verifies the top-level properties real ARM requires and
// rejects the one construct the evaluator does not implement.
func checkRequired(raw map[string]any) error {
	if s, _ := raw["$schema"].(string); s == "" {
		return invalid("The template is missing the required '$schema' property.")
	}

	if s, _ := raw["contentVersion"].(string); s == "" {
		return invalid("The template is missing the required 'contentVersion' property.")
	}

	if _, isArr := raw["resources"].([]any); !isArr {
		return invalid("The template is missing the required 'resources' array.")
	}

	if fns, present := raw["functions"]; present && !isEmpty(fns) {
		return invalid("User-defined functions are not supported by cloudemu deployments.")
	}

	return nil
}

func (t *Template) parseParameters(raw map[string]any) error {
	t.paramDefs = map[string]map[string]any{}

	params, ok := raw["parameters"].(map[string]any)
	if !ok {
		return nil
	}

	for name, d := range params {
		def, isMap := d.(map[string]any)
		if !isMap {
			return invalid("The template parameter '" + name + "' must be an object with a type.")
		}

		if _, hasType := def["type"].(string); !hasType {
			return invalid("The template parameter '" + name + "' is missing its 'type'.")
		}

		t.paramDefs[name] = def
	}

	return nil
}

func (t *Template) parseVariables(raw map[string]any) error {
	vars, ok := raw["variables"].(map[string]any)
	if !ok {
		return nil
	}

	for name, def := range vars {
		if name != keyCopy {
			t.varDefs[name] = def
			continue
		}

		loops, isArr := def.([]any)
		if !isArr {
			return invalid("variables.copy must be an array of copy loops.")
		}

		for _, l := range loops {
			loop, isMap := l.(map[string]any)
			n, _ := loop["name"].(string)

			if !isMap || n == "" {
				return invalid("each variables.copy element needs a name, count and input.")
			}

			t.varCopies[strings.ToLower(n)] = copyVariable{name: n, count: loop["count"], input: loop["input"]}
		}
	}

	return nil
}

func (t *Template) variableDef(name string) (any, bool) {
	for k, v := range t.varDefs {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}

	if cv, ok := t.varCopies[strings.ToLower(name)]; ok {
		return cv, true
	}

	return nil, false
}

// Hash returns a stable decimal hash of the template, shaped like the
// templateHash real ARM reports.
func (t *Template) Hash() string {
	b, _ := json.Marshal(t.raw) // map keys marshal sorted, so the hash is stable

	h := fnv.New64a()
	_, _ = h.Write(b)

	return strconv.FormatUint(h.Sum64(), 10)
}

// ParameterNames returns the template's parameter names, sorted.
func (t *Template) ParameterNames() []string {
	out := make([]string, 0, len(t.paramDefs))
	for k := range t.paramDefs {
		out = append(out, k)
	}

	sort.Strings(out)

	return out
}

// Parameter is a resolved deployment parameter.
type Parameter struct {
	Type   string
	Value  any
	Secure bool
}

// Session is a template bound to one deployment: its parameters are resolved
// and validated, and its variables are evaluated.
type Session struct {
	t      *Template
	c      *Context
	params map[string]Parameter
}

// NewSession resolves the deployment parameters (provided values over template
// defaults), validates them against their definitions and evaluates every
// variable, so a malformed template fails before any resource is touched.
func (t *Template) NewSession(env *Env, provided map[string]any) (*Session, error) {
	for name := range provided {
		if _, ok := t.findParam(name); !ok {
			return nil, invalid("The template parameters '" + name + "' in the parameters file are not valid; they are not present in " +
				"the original template and can therefore not be provided at deployment time. The only supported parameters for this " +
				"template are '" + strings.Join(t.ParameterNames(), ", ") + "'.")
		}
	}

	c := &Context{
		env:       *env,
		tpl:       t,
		params:    map[string]any{},
		vars:      map[string]any{},
		resolving: map[string]bool{},
	}

	s := &Session{t: t, c: c, params: map[string]Parameter{}}

	if err := s.resolveParams(provided); err != nil {
		return nil, err
	}

	names := make([]string, 0, len(t.varDefs))
	for k := range t.varDefs {
		names = append(names, k)
	}

	for _, cv := range t.varCopies {
		names = append(names, cv.name)
	}

	sort.Strings(names)

	for _, n := range names {
		if _, err := c.variable(n); err != nil {
			return nil, err
		}
	}

	return s, nil
}

func (t *Template) findParam(name string) (string, bool) {
	for k := range t.paramDefs {
		if strings.EqualFold(k, name) {
			return k, true
		}
	}

	return "", false
}

// Parameters returns the resolved parameters by name.
func (s *Session) Parameters() map[string]Parameter { return s.params }

func (s *Session) resolveParams(provided map[string]any) error {
	byName := map[string]any{}

	for k, v := range provided {
		canonical, _ := s.t.findParam(k)
		byName[canonical] = v
	}

	names := s.t.ParameterNames()

	var missing []string

	for _, name := range names {
		def := s.t.paramDefs[name]

		v, ok := byName[name]
		if !ok {
			d, hasDefault := def["defaultValue"]
			if !hasDefault {
				missing = append(missing, name)
				continue
			}

			ev, err := s.c.evalValue(d)
			if err != nil {
				return err
			}

			v = ev
		}

		declared, _ := def["type"].(string)
		typ := strings.ToLower(declared)

		if err := validateParam(name, typ, def, v); err != nil {
			return err
		}

		s.c.params[name] = v
		s.params[name] = Parameter{Type: canonicalType(typ), Value: v, Secure: strings.HasPrefix(typ, "secure")}
	}

	if len(missing) > 0 {
		return invalid("The value for the template parameter '" + missing[0] + "' is not provided. " +
			"Please see https://aka.ms/arm-deploy/#parameter-file for usage details.")
	}

	return nil
}

// Output is an evaluated template output.
type Output struct {
	Type  string
	Value any
}

// Outputs evaluates the template's outputs. It runs after the resources are
// deployed, so outputs can read them through reference().
func (s *Session) Outputs() (map[string]Output, error) {
	out := make(map[string]Output, len(s.t.outputs))

	for name, d := range s.t.outputs {
		def, ok := d.(map[string]any)
		if !ok {
			return nil, invalid("The template output '" + name + "' must be an object with a type and value.")
		}

		if cond, has := def["condition"]; has {
			v, err := s.c.evalValue(cond)
			if err != nil {
				return nil, err
			}

			on, err := toBool("condition", v)
			if err != nil {
				return nil, err
			}

			if !on {
				continue
			}
		}

		v, err := s.outputValue(name, def)
		if err != nil {
			return nil, err
		}

		typ, _ := def["type"].(string)
		out[name] = Output{Type: canonicalType(typ), Value: v}
	}

	return out, nil
}

// outputValue evaluates the value of the output name. An output with a copy
// loop is an array with one item for each iteration.
func (s *Session) outputValue(name string, def map[string]any) (any, error) {
	raw, isCopy := def[keyCopy]
	if !isCopy {
		return s.c.evalValue(def["value"])
	}

	loop, _ := raw.(map[string]any)

	input, hasInput := loop["input"]
	if !hasInput {
		return nil, invalid("The template output '" + name + "' must have a copy object with a count and an input.")
	}

	return s.c.evalCopy("", loop["count"], input)
}
