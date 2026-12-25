package apigatewayv2

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const (
	kwItems                 = "items"
	typeArray               = "array"
	typeObject              = "object"
	typeString              = "string"
	defaultModelContentType = "application/json"
	maxModelNameLen         = 128
	maxModelDepth           = 32
)

var modelNameRe = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// jsonSchemaTypes are the draft 4 primitive type names.
//
//nolint:gochecknoglobals // read-only lookup table
var jsonSchemaTypes = map[string]bool{
	typeString: true, "number": true, "integer": true, "boolean": true, typeObject: true, typeArray: true, "null": true, "any": true,
}

// CreateModel adds a model to a WebSocket API.
func (m *Mock) CreateModel(_ context.Context, apiID string, in *driver.CreateModelInput) (*driver.Model, error) {
	md := &driver.Model{
		ModelID: genID(), Name: in.Name, ContentType: orDefault(in.ContentType, defaultModelContentType),
		Description: in.Description, Schema: in.Schema,
	}

	if err := validateModel(md); err != nil {
		return nil, err
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var result *driver.Model

	editErr := m.editAPI(ad, func(ad *apiData) error {
		if err := webSocketOnly(ad, "Models"); err != nil {
			return err
		}

		if modelNameTaken(ad, md.Name, "") {
			return cerrors.Newf(cerrors.AlreadyExists, "Model name already exists: %s", md.Name)
		}

		ad.models[md.ModelID] = md
		out := *md

		result = &out

		return nil
	})

	return result, editErr
}

func modelNameTaken(ad *apiData, name, except string) bool {
	for id, md := range ad.models {
		if id != except && md.Name == name {
			return true
		}
	}

	return false
}

// validateModel checks the name, description and (for JSON models) the schema.
func validateModel(md *driver.Model) error {
	if md.Name == "" || len(md.Name) > maxModelNameLen || !modelNameRe.MatchString(md.Name) {
		return badRequest("Model name must be alphanumeric and at most %d characters", maxModelNameLen)
	}

	if len(md.Description) > maxDescriptionLen {
		return badRequest("Description must be at most %d characters", maxDescriptionLen)
	}

	if md.Schema == "" {
		return badRequest("Schema is required")
	}

	if md.ContentType != defaultModelContentType {
		return nil
	}

	if errs := schemaErrors(md.Schema); len(errs) > 0 {
		return badRequest("Invalid model specified: Validation Result: warnings : [], errors : [%s]", strings.Join(errs, ", "))
	}

	return nil
}

// schemaErrors reports why a document is not a usable JSON schema draft 4 model.
func schemaErrors(schema string) []string {
	var doc any
	if err := json.Unmarshal([]byte(schema), &doc); err != nil {
		return []string{"Invalid JSON: " + err.Error()}
	}

	obj, ok := doc.(map[string]any)
	if !ok {
		return []string{"Schema must be a JSON object"}
	}

	var errs []string

	checkSchemaNode(obj, "$", 0, &errs)

	return errs
}

// schemaMapKeywords hold an object of named sub-schemas; schemaListKeywords a
// non-empty array of sub-schemas.
//
//nolint:gochecknoglobals // read-only keyword tables
var (
	schemaMapKeywords  = []string{"properties", "patternProperties", "definitions"}
	schemaListKeywords = []string{"allOf", "anyOf", "oneOf"}
)

// checkSchemaNode validates the keywords of one draft 4 schema node and recurses
// into its sub-schemas. Keywords it does not model are accepted untouched.
func checkSchemaNode(node map[string]any, path string, depth int, errs *[]string) {
	if depth > maxModelDepth {
		*errs = append(*errs, path+": schema is nested too deeply")
		return
	}

	checkTypeKeyword(node, path, errs)
	checkRequiredKeyword(node, path, errs)

	for _, kw := range schemaMapKeywords {
		if v, present := node[kw]; present {
			checkSchemaMap(v, path+"."+kw, depth, errs)
		}
	}

	for _, kw := range schemaListKeywords {
		if v, present := node[kw]; present {
			checkSchemaList(v, path+"."+kw, depth, errs)
		}
	}

	if v, present := node["not"]; present {
		checkSubSchema(v, path+".not", depth, errs)
	}

	for _, kw := range []string{kwItems, "additionalItems", "additionalProperties"} {
		if v, present := node[kw]; present {
			checkItemsLike(kw, v, path+"."+kw, depth, errs)
		}
	}

	if v, present := node["dependencies"]; present {
		checkDependencies(v, path+".dependencies", depth, errs)
	}
}

// checkItemsLike accepts the forms of items, additionalItems and
// additionalProperties: a schema, a tuple of schemas (items only) or a boolean
// (additional* only).
func checkItemsLike(kw string, v any, path string, depth int, errs *[]string) {
	switch t := v.(type) {
	case bool:
		if kw == kwItems {
			*errs = append(*errs, path+": must be a schema or an array of schemas")
		}
	case []any:
		if kw != kwItems {
			*errs = append(*errs, path+": must be a boolean or a schema")
			return
		}

		checkSchemaList(t, path, depth, errs)
	default:
		checkSubSchema(v, path, depth, errs)
	}
}

func checkSubSchema(v any, path string, depth int, errs *[]string) {
	child, ok := v.(map[string]any)
	if !ok {
		*errs = append(*errs, path+": must be an object")
		return
	}

	checkSchemaNode(child, path, depth+1, errs)
}

func checkSchemaMap(v any, path string, depth int, errs *[]string) {
	m, ok := v.(map[string]any)
	if !ok {
		*errs = append(*errs, path+": must be an object")
		return
	}

	for _, name := range sortedKeys(m) {
		checkSubSchema(m[name], path+"."+name, depth, errs)
	}
}

func checkSchemaList(v any, path string, depth int, errs *[]string) {
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		*errs = append(*errs, path+": must be a non-empty array of schemas")
		return
	}

	for i, e := range list {
		checkSubSchema(e, path+"."+strconv.Itoa(i), depth, errs)
	}
}

// checkDependencies validates dependencies: each value is a property-name array
// (property dependency) or a schema (schema dependency).
func checkDependencies(v any, path string, depth int, errs *[]string) {
	m, ok := v.(map[string]any)
	if !ok {
		*errs = append(*errs, path+": must be an object")
		return
	}

	for _, name := range sortedKeys(m) {
		if list, isList := m[name].([]any); isList {
			for _, e := range list {
				if _, isStr := e.(string); !isStr {
					*errs = append(*errs, path+"."+name+": must be an array of strings or a schema")
					break
				}
			}

			continue
		}

		checkSubSchema(m[name], path+"."+name, depth, errs)
	}
}

func checkTypeKeyword(node map[string]any, path string, errs *[]string) {
	typ, present := node["type"]
	if !present {
		return
	}

	switch t := typ.(type) {
	case string:
		if !jsonSchemaTypes[t] {
			*errs = append(*errs, fmt.Sprintf("%s.type: unknown type %q", path, t))
		}
	case []any:
		for _, e := range t {
			if s, ok := e.(string); !ok || !jsonSchemaTypes[s] {
				*errs = append(*errs, fmt.Sprintf("%s.type: unknown type %v", path, e))
			}
		}
	default:
		*errs = append(*errs, path+".type: must be a string or array of strings")
	}
}

func checkRequiredKeyword(node map[string]any, path string, errs *[]string) {
	req, present := node["required"]
	if !present {
		return
	}

	list, ok := req.([]any)
	if !ok {
		*errs = append(*errs, path+".required: must be an array of strings")
		return
	}

	for _, e := range list {
		if _, isStr := e.(string); !isStr {
			*errs = append(*errs, path+".required: must be an array of strings")
			return
		}
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}

func findModel(ad *apiData, id string) (*driver.Model, error) {
	md, ok := ad.models[id]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Invalid model identifier specified %s", id)
	}

	return md, nil
}

// GetModel returns one model.
func (m *Mock) GetModel(_ context.Context, apiID, modelID string) (*driver.Model, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	md, err := findModel(ad, modelID)
	if err != nil {
		return nil, err
	}

	out := *md

	return &out, nil
}

// GetModels lists one page of an API's models, ordered by id.
func (m *Mock) GetModels(_ context.Context, apiID string, page *driver.PageInput) ([]driver.Model, string, error) {
	return listPage(m, apiID, func(ad *apiData) map[string]*driver.Model { return ad.models },
		func(md *driver.Model) driver.Model { return *md },
		func(a, b driver.Model) bool { return a.ModelID < b.ModelID }, page)
}

// UpdateModel applies the non-nil fields of in to a model.
func (m *Mock) UpdateModel(_ context.Context, apiID, modelID string, in *driver.UpdateModelInput) (*driver.Model, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var result *driver.Model

	editErr := m.editAPI(ad, func(ad *apiData) error {
		md, err := findModel(ad, modelID)
		if err != nil {
			return err
		}

		next := *md
		setString(&next.Name, in.Name)
		setString(&next.ContentType, in.ContentType)
		setString(&next.Description, in.Description)
		setString(&next.Schema, in.Schema)

		if err := validateModel(&next); err != nil {
			return err
		}

		if modelNameTaken(ad, next.Name, modelID) {
			return cerrors.Newf(cerrors.AlreadyExists, "Model name already exists: %s", next.Name)
		}

		*md = next
		out := next

		result = &out

		return nil
	})

	return result, editErr
}

// DeleteModel removes a model.
func (m *Mock) DeleteModel(_ context.Context, apiID, modelID string) error {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		if _, err := findModel(ad, modelID); err != nil {
			return err
		}

		delete(ad.models, modelID)

		return nil
	})
}

// GetModelTemplate returns the Velocity mapping template that renders a payload
// of the model's shape.
func (m *Mock) GetModelTemplate(_ context.Context, apiID, modelID string) (string, error) {
	md, err := m.GetModel(context.Background(), apiID, modelID)
	if err != nil {
		return "", err
	}

	var schema map[string]any
	if err := json.Unmarshal([]byte(md.Schema), &schema); err != nil {
		return "", nil //nolint:nilerr // a non-JSON model has no generated template
	}

	var b strings.Builder

	b.WriteString("#set($inputRoot = $input.path('$'))\n")
	writeTemplateObject(&b, schema, "$inputRoot", 0)

	return b.String(), nil
}

// writeTemplateObject renders the properties of an object schema as a JSON
// template reading each value from the input path expr.
func writeTemplateObject(b *strings.Builder, schema map[string]any, expr string, depth int) {
	pad := strings.Repeat("  ", depth)
	props, _ := schema["properties"].(map[string]any)
	names := sortedKeys(props)

	b.WriteString(pad + "{\n")

	for i, name := range names {
		sep := ","
		if i == len(names)-1 {
			sep = ""
		}

		child, _ := props[name].(map[string]any)
		writeTemplateProperty(b, name, child, expr+"."+name, depth+1, sep)
	}

	b.WriteString(pad + "}")

	if depth == 0 {
		b.WriteString("\n")
	}
}

func writeTemplateProperty(b *strings.Builder, name string, schema map[string]any, expr string, depth int, sep string) {
	pad := strings.Repeat("  ", depth)

	switch typ, _ := schema["type"].(string); typ {
	case typeObject:
		fmt.Fprintf(b, "%s\"%s\" : \n", pad, name)
		writeTemplateObject(b, schema, expr, depth)
		b.WriteString(sep + "\n")
	case typeArray:
		fmt.Fprintf(b, "%s\"%s\" : [\n%s  #foreach($elem in %s)\n%s  \"$elem\"#if($foreach.hasNext),#end\n%s  #end\n%s]%s\n",
			pad, name, pad, expr, pad, pad, pad, sep)
	case typeString, "":
		fmt.Fprintf(b, "%s\"%s\" : \"%s\"%s\n", pad, name, expr, sep)
	default:
		fmt.Fprintf(b, "%s\"%s\" : %s%s\n", pad, name, expr, sep)
	}
}
