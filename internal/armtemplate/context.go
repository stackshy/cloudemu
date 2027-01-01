package armtemplate

import (
	"sort"
	"strings"
	"time"
)

// ReferenceReader resolves reference(): it returns the full ARM body of the
// deployed resource with the given id, read at apiVersion.
type ReferenceReader func(resourceID, apiVersion string) (map[string]any, error)

// ListCaller resolves listKeys() and other list*() functions: it calls the
// named POST action on the deployed resource at apiVersion with an optional
// JSON body.
type ListCaller func(resourceID, action, apiVersion string, body map[string]any) (map[string]any, error)

// ProviderType is one resource type of a resource provider, as providers()
// reports it: the type name relative to the namespace, its locations and its
// api-versions, newest first.
type ProviderType struct {
	Name        string
	Locations   []string
	APIVersions []string
}

// Provider is a resource provider and its resource types, as providers()
// reports it.
type Provider struct {
	Namespace string
	Types     []ProviderType
}

// ProviderLookup returns the resource provider a namespace names, matched in
// any case. providers() fails when it reports false.
type ProviderLookup func(namespace string) (Provider, bool)

// Env is the deployment scope a template is evaluated in.
type Env struct {
	Subscription     string
	TenantID         string
	ManagementGroup  string
	DeployerObjectID string
	DeployerUPN      string
	ResourceGroup    string
	Location         string
	DeploymentName   string
	Mode             string
	// Tags are the resource group's tags, returned by resourceGroup().tags.
	Tags map[string]string
	// Reader backs reference(); nil makes reference() fail.
	Reader ReferenceReader
	// List backs listKeys() and other list*() functions; nil makes them fail.
	List ListCaller
	// Providers backs providers(); nil makes providers() fail.
	Providers ProviderLookup
	// Start is when the deployment started; utcNow() returns it, as every
	// utcNow() in one ARM deployment reads the same time.
	Start time.Time
}

type copyFrame struct {
	name  string
	index int
}

// Context evaluates expressions against one deployment: resolved parameters,
// lazily evaluated variables and the active copy-loop frames.
type Context struct {
	env       Env
	tpl       *Template
	params    map[string]any
	vars      map[string]any
	resolving map[string]bool
	frames    []copyFrame
	index     resourceIndex
	copies    map[string][]*Resource
	lambdas   []map[string]any
}

func (c *Context) pushLambda(vars map[string]any) {
	c.lambdas = append(c.lambdas, vars)
}

func (c *Context) popLambda() {
	c.lambdas = c.lambdas[:len(c.lambdas)-1]
}

func (c *Context) lambdaVar(name string) (any, bool) {
	for i := len(c.lambdas) - 1; i >= 0; i-- {
		for k, v := range c.lambdas[i] {
			if strings.EqualFold(k, name) {
				return v, true
			}
		}
	}

	return nil, false
}

// resourceIndex resolves the name of a resource declared in the template to
// its id and apiVersion, for reference('name').
type resourceIndex func(nameOrID string) (id, apiVersion string, ok bool)

func (c *Context) pushFrame(name string, index int) {
	c.frames = append(c.frames, copyFrame{name: name, index: index})
}

func (c *Context) popFrame() { c.frames = c.frames[:len(c.frames)-1] }

func (c *Context) now() time.Time { return c.env.Start.UTC() }

// resourceGroupID is the id of the deployment's resource group.
func (c *Context) resourceGroupID() string {
	return "/subscriptions/" + c.env.Subscription + "/resourceGroups/" + c.env.ResourceGroup
}

// parameter returns a resolved parameter value.
func (c *Context) parameter(name string) (any, error) {
	for k, v := range c.params {
		if strings.EqualFold(k, name) {
			return v, nil
		}
	}

	return nil, invalid("The template parameter " + Quote(name) + " is not found. " +
		"Please see https://aka.ms/arm-deploy/#parameter-file for usage details.")
}

// variable returns a variable's value, evaluating it on first use.
func (c *Context) variable(name string) (any, error) {
	for k, v := range c.vars {
		if strings.EqualFold(k, name) {
			return v, nil
		}
	}

	def, ok := c.tpl.variableDef(name)
	if !ok {
		return nil, invalid("The template variable " + Quote(name) + " is not found. " +
			"Please see https://aka.ms/arm-syntax-variables for usage details.")
	}

	key := strings.ToLower(name)
	if c.resolving["var:"+key] {
		return nil, invalid("Circular reference detected on variable " + Quote(name) + ".")
	}

	c.resolving["var:"+key] = true
	defer delete(c.resolving, "var:"+key)

	var (
		v   any
		err error
	)

	if loop, isCopy := def.(copyVariable); isCopy {
		v, err = c.evalVariableCopy(loop)
	} else {
		v, err = c.evalValue(def)
	}

	if err != nil {
		return nil, err
	}

	c.vars[name] = v

	return v, nil
}

func (c *Context) evalVariableCopy(loop copyVariable) (any, error) {
	count, err := c.copyCount(loop.count)
	if err != nil {
		return nil, err
	}

	items := make([]any, 0, count)

	for i := range count {
		c.pushFrame(loop.name, i)

		item, ierr := c.evalValue(loop.input)

		c.popFrame()

		if ierr != nil {
			return nil, ierr
		}

		items = append(items, item)
	}

	return items, nil
}

// copyVariable is a variable defined by a top-level variables.copy loop.
type copyVariable struct {
	name  string
	count any
	input any
}

func sortStrings(s []string) { sort.Strings(s) }
