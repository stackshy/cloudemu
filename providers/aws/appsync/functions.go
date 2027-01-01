package appsync

import (
	"context"
	"regexp"
	"sort"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

// defaultFunctionVersion is the only functionVersion AppSync accepts for a VTL
// (mapping template) function.
const defaultFunctionVersion = "2018-05-29"

var functionNamePattern = regexp.MustCompile(`^[_A-Za-z][_0-9A-Za-z]*$`)

func (m *Mock) functionARN(apiID, functionID string) string {
	return idgen.AWSARN("appsync", m.opts.Region, m.opts.AccountID, "apis/"+apiID+"/functions/"+functionID)
}

// CreateFunction adds a pipeline function to an API.
func (m *Mock) CreateFunction(_ context.Context, in *driver.FunctionInput) (*driver.Function, error) {
	ad, err := m.getAPI(in.APIID)
	if err != nil {
		return nil, err
	}

	var result *driver.Function

	editErr := m.editAPI(ad, func(ad *apiData) error {
		if cerr := checkFunction(ad, in, ""); cerr != nil {
			return cerr
		}

		id, err := newAPIID()
		if err != nil {
			return err
		}

		f := m.newFunction(in, id)
		ad.functions[id] = f
		out := copyFunction(&f)

		result = &out

		return nil
	})

	return result, editErr
}

// GetFunction returns one function.
func (m *Mock) GetFunction(_ context.Context, apiID, functionID string) (*driver.Function, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	f, ok := ad.functions[functionID]
	if !ok {
		return nil, notFound("Function %s not found", functionID)
	}

	out := copyFunction(&f)

	return &out, nil
}

// UpdateFunction replaces a function's configuration, keeping its id and ARN.
func (m *Mock) UpdateFunction(_ context.Context, in *driver.FunctionInput) (*driver.Function, error) {
	ad, err := m.getAPI(in.APIID)
	if err != nil {
		return nil, err
	}

	var result *driver.Function

	err = m.editAPI(ad, func(ad *apiData) error {
		if _, ok := ad.functions[in.FunctionID]; !ok {
			return notFound("Function %s not found", in.FunctionID)
		}

		if cerr := checkFunction(ad, in, in.FunctionID); cerr != nil {
			return cerr
		}

		f := m.newFunction(in, in.FunctionID)
		ad.functions[in.FunctionID] = f
		out := copyFunction(&f)

		result = &out

		return nil
	})

	return result, err
}

// DeleteFunction removes a function that no pipeline resolver references.
func (m *Mock) DeleteFunction(_ context.Context, apiID, functionID string) error {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		if _, ok := ad.functions[functionID]; !ok {
			return notFound("Function %s not found", functionID)
		}

		for k := range ad.resolvers {
			r := ad.resolvers[k]
			if usesFunction(&r, functionID) {
				return concurrentModification("Function %s is in use by resolver %s", functionID, k)
			}
		}

		delete(ad.functions, functionID)

		return nil
	})
}

// ListFunctions returns a page of the API's functions, ordered by name.
func (m *Mock) ListFunctions(_ context.Context, apiID string, page driver.Page) ([]driver.Function, string, error) {
	if err := validatePage(page); err != nil {
		return nil, "", err
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, "", err
	}

	all := make([]driver.Function, 0, len(ad.functions))

	for id := range ad.functions {
		f := ad.functions[id]
		all = append(all, copyFunction(&f))
	}

	sort.Slice(all, func(i, j int) bool {
		if all[i].Name != all[j].Name {
			return all[i].Name < all[j].Name
		}

		return all[i].FunctionID < all[j].FunctionID
	})

	start, end, next := paginate(len(all), page)

	return all[start:end], next, nil
}

func usesFunction(r *driver.Resolver, functionID string) bool {
	for _, f := range r.PipelineFunctions {
		if f == functionID {
			return true
		}
	}

	return false
}

func (m *Mock) newFunction(in *driver.FunctionInput, id string) driver.Function {
	version := in.FunctionVersion
	if version == "" && in.RuntimeName == "" {
		version = defaultFunctionVersion
	}

	return driver.Function{
		APIID: in.APIID, FunctionID: id, FunctionArn: m.functionARN(in.APIID, id),
		Name: in.Name, Description: in.Description, DataSourceName: in.DataSourceName,
		FunctionVersion:         version,
		RequestMappingTemplate:  in.RequestMappingTemplate,
		ResponseMappingTemplate: in.ResponseMappingTemplate,
		Code:                    in.Code,
		RuntimeName:             in.RuntimeName,
		RuntimeVersion:          in.RuntimeVersion,
		MaxBatchSize:            in.MaxBatchSize,
		Extra:                   copyExtra(in.Extra),
	}
}

func copyFunction(f *driver.Function) driver.Function {
	out := *f
	out.Extra = copyExtra(f.Extra)

	return out
}

// checkFunction validates a function input; selfID is the function being
// updated (exempt from the duplicate-name check).
func checkFunction(ad *apiData, in *driver.FunctionInput, selfID string) error {
	if err := checkFunctionName(ad, in.Name, selfID); err != nil {
		return err
	}

	if err := checkFunctionSource(ad, in); err != nil {
		return err
	}

	if in.MaxBatchSize < 0 || in.MaxBatchSize > maxBatchSizeLimit {
		return badRequest("maxBatchSize must be between 0 and %d", maxBatchSizeLimit)
	}

	if in.FunctionVersion != "" && in.FunctionVersion != defaultFunctionVersion {
		return badRequest("functionVersion must be %s", defaultFunctionVersion)
	}

	return checkFunctionBody(in)
}

func checkFunctionName(ad *apiData, name, selfID string) error {
	if !functionNamePattern.MatchString(name) {
		return badRequest("1 validation error detected: Value '%s' at 'name' failed to satisfy constraint: "+
			"Member must satisfy regular expression pattern: [_A-Za-z][_0-9A-Za-z]*", name)
	}

	for id := range ad.functions {
		if id != selfID && ad.functions[id].Name == name {
			return badRequest("a function named %q already exists", name)
		}
	}

	return nil
}

func checkFunctionBody(in *driver.FunctionInput) error {
	rt := &driver.ResolverInput{
		RuntimeName: in.RuntimeName, RuntimeVersion: in.RuntimeVersion, Code: in.Code,
		RequestMappingTemplate: in.RequestMappingTemplate, ResponseMappingTemplate: in.ResponseMappingTemplate,
	}
	if err := checkRuntime(rt); err != nil {
		return err
	}

	if in.RuntimeName == "" && in.RequestMappingTemplate == "" {
		return badRequest("requestMappingTemplate is required for a function without a runtime")
	}

	return nil
}

func checkFunctionSource(ad *apiData, in *driver.FunctionInput) error {
	if in.DataSourceName == "" {
		return badRequest("dataSourceName is required")
	}

	if _, ok := ad.dataSrcs[in.DataSourceName]; !ok {
		return notFound("data source %q not found", in.DataSourceName)
	}

	return nil
}
