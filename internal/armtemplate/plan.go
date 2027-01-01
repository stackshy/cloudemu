package armtemplate

import (
	"slices"
	"strconv"
	"strings"
)

// Resource is one resource instance a deployment will create: a template
// resource entry after copy expansion and condition evaluation.
type Resource struct {
	ID            string
	Type          string
	Name          string
	APIVersion    string
	Subscription  string
	ResourceGroup string
	// CopyName and CopyIndex identify the loop instance; CopyName is empty for
	// a resource outside a copy loop.
	CopyName  string
	CopyIndex int
	// DependsOn holds the ids of the template resources this one waits for.
	DependsOn []string

	raw    map[string]any
	frames []copyFrame
	deps   []string
	parent *Resource
}

// skippedKeys are template-only resource properties that never reach the
// resource provider.
var skippedKeys = map[string]bool{ //nolint:gochecknoglobals // read-only lookup table
	"name": true, "type": true, "apiversion": true, "dependson": true, "condition": true, keyCopy: true,
	"comments": true, keyResources: true, "scope": true, "resourcegroup": true, "subscriptionid": true,
}

// Plan expands copy loops and conditions into resource instances and orders
// them so that every resource follows the resources it dependsOn. Evaluation of
// each resource's body is deferred to Body, which lets a body use reference()
// on resources deployed before it.
func (s *Session) Plan() ([]*Resource, error) {
	var all []*Resource

	for _, raw := range s.t.resources {
		got, err := s.expand(raw, nil, nil)
		if err != nil {
			return nil, err
		}

		all = append(all, got...)
	}

	byName := map[string]*Resource{}

	for _, r := range all {
		if _, dup := byName[strings.ToLower(r.Name)]; !dup {
			byName[strings.ToLower(r.Name)] = r
		}
	}

	s.c.copies = indexCopies(s.t.resources, all)

	s.c.index = func(nameOrID string) (string, string, bool) {
		for _, r := range all {
			if strings.EqualFold(r.ID, nameOrID) {
				return r.ID, r.APIVersion, true
			}
		}

		if r, ok := byName[strings.ToLower(nameOrID)]; ok {
			return r.ID, r.APIVersion, true
		}

		return "", "", false
	}

	if err := linkDeps(s, all); err != nil {
		return nil, err
	}

	return orderResources(all)
}

// linkDeps resolves every resource's declared and implicit dependencies.
func indexCopies(rawResources []any, all []*Resource) map[string][]*Resource {
	copies := map[string][]*Resource{}
	registerCopyNames(rawResources, copies)

	for _, r := range all {
		if r.CopyName != "" {
			key := strings.ToLower(r.CopyName)
			copies[key] = append(copies[key], r)
		}
	}

	for _, list := range copies {
		slices.SortFunc(list, func(a, b *Resource) int {
			return a.CopyIndex - b.CopyIndex
		})
	}

	return copies
}

func registerCopyNames(rawResources []any, copies map[string][]*Resource) {
	for _, raw := range rawResources {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		if cp, ok := m[keyCopy].(map[string]any); ok {
			if name, ok := cp["name"].(string); ok && name != "" {
				key := strings.ToLower(name)
				if _, exists := copies[key]; !exists {
					copies[key] = []*Resource{}
				}
			}
		}

		if children, ok := m[keyResources].([]any); ok {
			registerCopyNames(children, copies)
		}
	}
}

func linkDeps(s *Session, all []*Resource) error {
	for _, r := range all {
		s.addImplicitDeps(r, all)
	}

	for _, r := range all {
		if err := resolveDeps(r, all); err != nil {
			return err
		}
	}

	return nil
}

func (s *Session) expand(raw any, parent *Resource, frames []copyFrame) ([]*Resource, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, invalid("Each template resource must be an object.")
	}

	cp, hasCopy := m[keyCopy].(map[string]any)
	if !hasCopy {
		return s.instantiate(m, parent, frames, "", 0)
	}

	name, _ := cp["name"].(string)
	if name == "" {
		return nil, invalid("A resource copy element requires a name.")
	}

	s.c.frames = frames

	count, err := s.c.copyCount(cp["count"])
	if err != nil {
		return nil, err
	}

	var out []*Resource

	for i := range count {
		withFrame := append(append([]copyFrame{}, frames...), copyFrame{name: name, index: i})

		got, instErr := s.instantiate(m, parent, withFrame, name, i)
		if instErr != nil {
			return nil, instErr
		}

		out = append(out, got...)
	}

	return out, nil
}

func (s *Session) instantiate(m map[string]any, parent *Resource, frames []copyFrame, copyName string, copyIndex int) ([]*Resource, error) {
	s.c.frames = frames

	on, err := s.condition(m)
	if err != nil || !on {
		return nil, err
	}

	r := &Resource{raw: m, frames: frames, parent: parent, CopyName: copyName, CopyIndex: copyIndex}

	if idErr := s.identify(r, m); idErr != nil {
		return nil, idErr
	}

	if parent != nil {
		r.deps = append(r.deps, parent.ID)
	}

	deps, err := s.dependsOn(m)
	if err != nil {
		return nil, err
	}

	r.deps = append(r.deps, deps...)

	out := []*Resource{r}

	children, _ := m[keyResources].([]any)
	for _, child := range children {
		got, err := s.expand(child, r, frames)
		if err != nil {
			return nil, err
		}

		out = append(out, got...)
	}

	return out, nil
}

// dependsOn evaluates a resource's dependsOn entries.
func (s *Session) dependsOn(m map[string]any) ([]string, error) {
	entries, _ := m[keyDependsOn].([]any)
	out := make([]string, 0, len(entries))

	for _, d := range entries {
		v, err := s.c.evalValue(d)
		if err != nil {
			return nil, err
		}

		out = append(out, toStr(v))
	}

	return out, nil
}

func (s *Session) condition(m map[string]any) (bool, error) {
	cond, has := m["condition"]
	if !has {
		return true, nil
	}

	v, err := s.c.evalValue(cond)
	if err != nil {
		return false, err
	}

	return toBool("condition", v)
}

// text evaluates the string property key of a resource object; a missing
// property is the empty string. An object or an array is not a string: its JSON
// must not become a name or a part of a resource id.
func (s *Session) text(m map[string]any, key string) (string, error) {
	raw, ok := m[key]
	if !ok {
		return "", nil
	}

	v, err := s.c.evalValue(raw)
	if err != nil {
		return "", err
	}

	text, ok := scalarStr(v)
	if !ok {
		return "", invalid("The template resource property " + Quote(key) +
			" is not valid: expected a value of type 'String', but received an object or an array.")
	}

	return text, nil
}

// identify evaluates a resource's type, name, apiVersion and scope and builds
// its id.
func (s *Session) identify(r *Resource, m map[string]any) error {
	typ, err := s.text(m, keyType)
	if err != nil {
		return err
	}

	name, err := s.text(m, keyName)
	if err != nil {
		return err
	}

	if r.APIVersion, err = s.text(m, "apiVersion"); err != nil {
		return err
	}

	if typ == "" || name == "" || r.APIVersion == "" {
		return invalid("Each template resource requires 'type', 'name' and 'apiVersion'.")
	}

	if r.parent != nil {
		typ = r.parent.Type + "/" + typ
		name = r.parent.Name + "/" + name
	}

	r.Type, r.Name = typ, name

	return s.place(r, m)
}

// place evaluates a resource's scope and builds its id there.
func (s *Session) place(r *Resource, m map[string]any) error {
	err := s.scope(r, m)
	if err != nil {
		return err
	}

	if r.ResourceGroup == "" && !subscriptionLevelType(r.Type) {
		return invalid("The resource type " + Quote(r.Type) + " cannot be deployed at subscription scope without a resource group. " +
			"Add a 'resourceGroup' property to the resource or deploy it with a nested deployment into a resource group.")
	}

	r.ID, err = buildID(r.Subscription, r.ResourceGroup, r.Type, r.Name)

	return err
}

const (
	typeResourceGroups = "Microsoft.Resources/resourceGroups"
	typeDeployments    = "Microsoft.Resources/deployments"
)

// subscriptionLevelTypes are the resource types, besides resource groups and
// deployments, that exist directly under a subscription.
var subscriptionLevelTypes = []string{ //nolint:gochecknoglobals // read-only lookup table
	"Microsoft.Authorization/", "Microsoft.Management/", "Microsoft.Security/", "Microsoft.Consumption/",
	"Microsoft.Insights/diagnosticSettings", "Microsoft.Resources/tags", "Microsoft.Resources/policy",
}

// subscriptionLevelType reports whether a resource of typ can deploy at
// subscription scope without a resource group.
func subscriptionLevelType(typ string) bool {
	if strings.EqualFold(typ, typeResourceGroups) || strings.EqualFold(typ, typeDeployments) {
		return true
	}

	lower := strings.ToLower(typ)

	for _, p := range subscriptionLevelTypes {
		if strings.HasPrefix(lower, strings.ToLower(p)) {
			return true
		}
	}

	return false
}

// scope sets the subscription and resource group a resource deploys to: the
// deployment's own unless the resource names others.
func (s *Session) scope(r *Resource, m map[string]any) error {
	r.Subscription, r.ResourceGroup = s.c.env.Subscription, s.c.env.ResourceGroup

	sub, err := s.text(m, "subscriptionId")
	if err != nil {
		return err
	}

	rg, err := s.text(m, "resourceGroup")
	if err != nil {
		return err
	}

	if sub != "" {
		r.Subscription = sub
	}

	if rg != "" {
		r.ResourceGroup = rg
	}

	return nil
}

func buildID(sub, rg, typ, name string) (string, error) {
	typeParts := strings.Split(typ, "/")
	nameParts := strings.Split(name, "/")

	if len(typeParts) < pair || len(nameParts) != len(typeParts)-1 {
		return "", invalid("The template resource " + Quote(name) + " for type " + Quote(typ) + " has incorrect segment lengths. " +
			"A nested resource type must have identical number of segments as its resource name. A root resource type must have " +
			"segment length one greater than its resource name.")
	}

	var b strings.Builder

	switch {
	case strings.EqualFold(typ, typeResourceGroups):
		return "/subscriptions/" + sub + "/resourceGroups/" + name, nil
	case rg == "":
		b.WriteString("/subscriptions/" + sub + "/providers/" + typeParts[0])
	default:
		b.WriteString("/subscriptions/" + sub + "/resourceGroups/" + rg + "/providers/" + typeParts[0])
	}

	for i, n := range nameParts {
		b.WriteString("/" + typeParts[i+1] + "/" + n)
	}

	return b.String(), nil
}

func resolveDeps(r *Resource, all []*Resource) error {
	seen := map[string]bool{}

	for _, dep := range r.deps {
		var matches []*Resource

		for _, o := range all {
			if o != r && matchesDep(o, dep) {
				matches = append(matches, o)
			}
		}

		if len(matches) == 0 {
			if strings.HasPrefix(dep, "/") {
				continue // an existing resource outside the template
			}

			return invalid("The resource " + Quote(dep) + " is not defined in the template. " +
				"Please see https://aka.ms/arm-syntax-resources for usage details.")
		}

		for _, m := range matches {
			if !seen[m.ID] {
				seen[m.ID] = true

				r.DependsOn = append(r.DependsOn, m.ID)
			}
		}
	}

	return nil
}

func matchesDep(o *Resource, dep string) bool {
	switch {
	case strings.HasPrefix(dep, "/"):
		return strings.EqualFold(o.ID, dep)
	case o.CopyName != "" && strings.EqualFold(o.CopyName, dep):
		return true
	default:
		return strings.EqualFold(o.Name, dep) || strings.EqualFold(o.Type+"/"+o.Name, dep)
	}
}

// orderResources sorts resources so each follows its dependencies, keeping
// template order otherwise.
func orderResources(all []*Resource) ([]*Resource, error) {
	done := map[string]bool{}
	out := make([]*Resource, 0, len(all))
	pending := all

	for len(pending) > 0 {
		var next []*Resource

		progressed := false

		for _, r := range pending {
			ready := true

			for _, d := range r.DependsOn {
				if !done[d] {
					ready = false
					break
				}
			}

			if !ready {
				next = append(next, r)
				continue
			}

			done[r.ID] = true
			progressed = true

			out = append(out, r)
		}

		if !progressed {
			return nil, invalid("Circular dependency detected on resource " + Quote(next[0].ID) + ". " +
				"Please see https://aka.ms/arm-syntax-resources for usage details.")
		}

		pending = next
	}

	return out, nil
}

// Body evaluates one planned resource into the body sent to its provider: the
// resource object without the template-only keys. It must run after the
// resources r depends on were deployed.
func (s *Session) Body(r *Resource) (map[string]any, error) {
	s.c.frames = r.frames

	inner := isInnerDeployment(r)
	out := make(map[string]any, len(r.raw))

	for k, v := range r.raw {
		if skippedKeys[strings.ToLower(k)] {
			continue
		}

		if inner && k == keyProperties {
			props, err := s.innerProperties(v)
			if err != nil {
				return nil, err
			}

			out[k] = props

			continue
		}

		ev, err := s.c.evalValue(v)
		if err != nil {
			return nil, err
		}

		out[k] = ev
	}

	return out, nil
}

// isInnerDeployment reports a nested deployment resource whose template is
// evaluated in its own scope (expressionEvaluationOptions.scope = inner), which
// is how Bicep modules compile.
func isInnerDeployment(r *Resource) bool {
	if !strings.EqualFold(r.Type, "Microsoft.Resources/deployments") {
		return false
	}

	props, _ := r.raw[keyProperties].(map[string]any)
	opts, _ := props["expressionEvaluationOptions"].(map[string]any)
	scope, _ := opts["scope"].(string)

	return strings.EqualFold(scope, "inner")
}

// innerProperties evaluates a nested deployment's properties in the outer
// scope but leaves its template untouched for the inner deployment to evaluate.
func (s *Session) innerProperties(v any) (any, error) {
	props, ok := v.(map[string]any)
	if !ok {
		return v, nil
	}

	out := make(map[string]any, len(props))

	for k, e := range props {
		if k == "template" {
			out[k] = e
			continue
		}

		ev, err := s.c.evalValue(e)
		if err != nil {
			return nil, err
		}

		out[k] = ev
	}

	return out, nil
}

// Instance returns r's name qualified by its copy index, for messages.
func (r *Resource) Instance() string {
	if r.CopyName == "" {
		return r.Name
	}

	return r.Name + " (" + r.CopyName + "[" + strconv.Itoa(r.CopyIndex) + "])"
}
