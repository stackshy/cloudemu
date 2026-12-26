package postgresflex

import (
	_ "embed" // server parameter catalog
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// serverParametersJSON is the server parameter reference of Azure Database for
// PostgreSQL, one line per parameter and group of major versions
// (learn.microsoft.com/azure/postgresql/parameters/concepts-parameters).
//
//go:embed catalog/server_parameters.json
var serverParametersJSON []byte

const (
	kindDynamic  = "dynamic"
	kindReadOnly = "read-only"

	typeBoolean     = "Boolean"
	typeInteger     = "Integer"
	typeNumeric     = "Numeric"
	typeEnumeration = "Enumeration"
	typeSet         = "Set"
	typeString      = "String"

	sizedByMemory  = "memory"
	sizedByStorage = "storage"

	sourceDefault = "system-default"
	sourceUser    = "user-override"

	floatBits = 64

	// GiB of memory per vCore: general purpose (D series) and memory optimized
	// (E series).
	memoryPerCoreD = 4
	memoryPerCoreE = 8
	// Burstable sizes: B1ms has 2 GiB, B2s has 2 GiB per vCore, the other ms
	// sizes follow the D series.
	memoryB1ms      = 2
	memoryPerCoreBs = 2

	defaultMajorVersion = 16

	subConfigurations = "configurations"
)

// serverParameter describes one server parameter for some major versions.
type serverParameter struct {
	Name        string `json:"name"`
	Versions    []int  `json:"versions"`
	Type        string `json:"type"`
	Default     string `json:"default"`
	Allowed     string `json:"allowed"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Doc         string `json:"doc"`
	// SizedBy names the server resource the default depends on, and Sizes maps
	// each documented size to its default. An empty Default goes with it.
	SizedBy string         `json:"sizedBy"`
	Sizes   []sizedDefault `json:"sizes"`
}

// sizedDefault is a default value from a resource size (GiB or vCores) up.
type sizedDefault struct {
	size  int
	value string
}

func (d *sizedDefault) UnmarshalJSON(b []byte) error {
	return json.Unmarshal(b, &[]any{&d.size, &d.value})
}

// parameterCatalog holds the parameters of each major version, by lower-case
// name.
type parameterCatalog map[int]map[string]*serverParameter

//nolint:gochecknoglobals // immutable catalog, parsed once from the embedded file.
var loadCatalog = sync.OnceValue(func() parameterCatalog {
	var params []serverParameter
	if err := json.Unmarshal(serverParametersJSON, &params); err != nil {
		panic(fmt.Sprintf("postgresflex: server parameter catalog: %v", err)) // a build defect
	}

	out := parameterCatalog{}

	for i := range params {
		for _, v := range params[i].Versions {
			if out[v] == nil {
				out[v] = map[string]*serverParameter{}
			}

			out[v][strings.ToLower(params[i].Name)] = &params[i]
		}
	}

	return out
})

// parametersFor returns the catalog of a server's major version, or the closest
// one it has.
func parametersFor(inst *rdsdriver.Instance) (major int, params map[string]*serverParameter) {
	catalog := loadCatalog()

	text, _, _ := strings.Cut(inst.EngineVersion, ".")

	want, err := strconv.Atoi(text)
	if err != nil {
		want = defaultMajorVersion
	}

	for v := range catalog {
		if params == nil || abs(v-want) < abs(major-want) || (abs(v-want) == abs(major-want) && v < major) {
			major, params = v, catalog[v]
		}
	}

	return major, params
}

func abs(n int) int { return max(n, -n) }

// sortedNames returns the parameter names in the order Azure lists them.
func sortedNames(params map[string]*serverParameter) []string {
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}

	slices.Sort(names)

	return names
}

// defaultFor returns the parameter's default on inst.
func (p *serverParameter) defaultFor(inst *rdsdriver.Instance) string {
	if len(p.Sizes) == 0 {
		return p.Default
	}

	cores, memory := skuSize(inst.InstanceClass)

	size := cores

	switch p.SizedBy {
	case sizedByMemory:
		size = memory
	case sizedByStorage:
		size = inst.AllocatedStorage
	}

	out := p.Sizes[0].value

	for _, s := range p.Sizes {
		if s.size <= size {
			out = s.value
		}
	}

	return out
}

// skuSize returns the vCores and the memory in GiB of a compute size such as
// Standard_D4ds_v5. An unknown size counts as the smallest one.
func skuSize(sku string) (cores, memory int) {
	m := regexp.MustCompile(`^Standard_([BDE])(\d+)([a-z]*)`).FindStringSubmatch(sku)
	if m == nil {
		return 1, 1
	}

	cores, _ = strconv.Atoi(m[2]) // digits only

	switch {
	case m[1] == "E":
		return cores, cores * memoryPerCoreE
	case m[1] == "B" && m[3] == "ms" && cores == 1:
		return cores, memoryB1ms
	case m[1] == "B" && m[3] == "s":
		return cores, cores * memoryPerCoreBs
	default:
		return cores, cores * memoryPerCoreD
	}
}

// check returns an error when value is not allowed for the parameter.
func (p *serverParameter) check(value string) error {
	if p.Kind != kindReadOnly && p.allows(value) {
		return nil
	}

	return rdsdriver.AzureErrorf(cerrors.InvalidArgument, rdsdriver.AzureCodeInvalidParameterValue,
		"Invalid value given for parameter configurationValue. Specify a valid parameter value.")
}

func (p *serverParameter) allows(value string) bool {
	switch p.Type {
	case typeInteger:
		n, err := strconv.ParseInt(value, 10, floatBits)
		return err == nil && p.inRange(float64(n))
	case typeNumeric:
		n, err := strconv.ParseFloat(value, floatBits)
		return err == nil && !math.IsNaN(n) && p.inRange(n)
	case typeBoolean, typeEnumeration:
		return p.lists(value)
	case typeSet:
		return p.listsAll(value)
	case typeString:
		ok, err := regexp.MatchString("^(?:"+p.Allowed+")$", value)
		return err != nil || ok
	default:
		return true
	}
}

// lists reports whether value is one of the comma-separated allowed values.
func (p *serverParameter) lists(value string) bool {
	return slices.ContainsFunc(strings.Split(p.Allowed, ","), func(a string) bool { return strings.EqualFold(a, value) })
}

// listsAll reports whether every item of a comma-separated value is allowed.
func (p *serverParameter) listsAll(value string) bool {
	return value == "" || !slices.ContainsFunc(strings.Split(value, ","), func(item string) bool {
		return !p.lists(strings.TrimSpace(item))
	})
}

// inRange checks n against an allowed range "min-max", or a single value.
func (p *serverParameter) inRange(n float64) bool {
	m := regexp.MustCompile(`^(-?[\d.]+)(?:-(-?[\d.]+(?:e\+\d+)?))?$`).FindStringSubmatch(p.Allowed)
	if m == nil {
		return false
	}

	low, _ := strconv.ParseFloat(m[1], floatBits) // the catalog test parses every range
	high := low

	if m[2] != "" {
		high, _ = strconv.ParseFloat(m[2], floatBits)
	}

	return n >= low && n <= high
}

// configuration builds the parameter's view on inst. override is the stored
// user value, or nil.
func (m *Mock) configuration(
	inst *rdsdriver.Instance, major int, p *serverParameter, override *rdsdriver.Configuration,
) rdsdriver.Configuration {
	def := p.defaultFor(inst)
	out := rdsdriver.Configuration{
		Server: inst.ID, Name: p.Name, Value: def, Source: sourceDefault, DataType: p.Type,
		DefaultValue: def, AllowedValues: p.Allowed, ARN: m.childARN(inst.ID, subConfigurations, p.Name),
		Description:       p.Description,
		DocumentationLink: strings.ReplaceAll(p.Doc, "{version}", strconv.Itoa(major)),
		IsDynamicConfig:   p.Kind == kindDynamic,
		IsReadOnly:        p.Kind == kindReadOnly,
	}

	if override != nil {
		out.Value = override.Value
		out.IsConfigPendingRestart = override.IsConfigPendingRestart

		if out.Value != def {
			out.Source = sourceUser
		}
	}

	return out
}
