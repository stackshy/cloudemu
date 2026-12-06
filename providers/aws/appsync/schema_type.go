package appsync

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/gqlschema"
	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

func (m *Mock) typeARN(apiID, name string) string {
	return m.apiARN(apiID) + "/types/" + name
}

// parseOneType parses a single-type SDL definition for CreateType/UpdateType.
func parseOneType(in *driver.TypeInput) (*gqlschema.Definition, error) {
	if err := checkFormat(in.Format); err != nil {
		return nil, err
	}

	if in.Format == driver.FormatJSON {
		return nil, badRequest("JSON type definitions are not supported; send the type as SDL")
	}

	s, err := gqlschema.Parse(in.Definition)
	if err != nil {
		return nil, badRequest("%s", err.Error())
	}

	if len(s.Definitions) != 1 || s.Roots != nil || len(s.Directives) != 0 {
		return nil, badRequest("the definition must contain exactly one type")
	}

	return &s.Definitions[0], nil
}

// mutateSchema applies fn to the parsed schema under the API's write lock and
// stores the re-emitted SDL.
// schemaEdit changes the parsed schema in place; the result is stored as SDL.
type schemaEdit func(ad *apiData, s *gqlschema.Schema) error

func (m *Mock) mutateSchema(apiID string, fn schemaEdit) error {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return err
	}

	ad.mu.Lock()
	defer ad.mu.Unlock()

	s := &gqlschema.Schema{}

	if ad.schemaSet {
		if s, err = ad.parsed(); err != nil {
			return err
		}
	}

	if ferr := fn(ad, s); ferr != nil {
		return ferr
	}

	ad.schemaSDL = s.SDL()
	ad.schemaSet = true

	if ad.schemaStatus.Status == "" {
		ad.schemaStatus = driver.SchemaStatus{Status: driver.SchemaSuccess, Details: schemaCreated}
	}

	return nil
}

func (m *Mock) typeOut(apiID string, s *gqlschema.Schema, d *gqlschema.Definition, format string) (driver.Type, error) {
	out := driver.Type{
		Name: d.Name, ARN: m.typeARN(apiID, d.Name), Description: d.Description,
		Definition: strings.TrimSpace(d.Source), Format: format,
	}

	if format == driver.FormatJSON {
		b, err := json.Marshal(gqlschema.IntrospectType(s, d))
		if err != nil {
			return out, err
		}

		out.Definition = string(b)
	}

	return out, nil
}

// CreateType adds one type to the API's schema.
func (m *Mock) CreateType(_ context.Context, in *driver.TypeInput) (*driver.Type, error) {
	def, err := parseOneType(in)
	if err != nil {
		return nil, err
	}

	if _, err = m.getAPI(in.APIID); err != nil {
		return nil, err
	}

	var s *gqlschema.Schema

	err = m.mutateSchema(in.APIID, func(_ *apiData, sc *gqlschema.Schema) error {
		if _, exists := sc.Lookup(def.Name); exists || gqlschema.IsBuiltinScalar(def.Name) {
			return badRequest("type %q already exists", def.Name)
		}

		sc.Definitions = append(sc.Definitions, *def)
		s = sc

		return nil
	})
	if err != nil {
		return nil, err
	}

	out, err := m.typeOut(in.APIID, s, def, in.Format)

	return &out, err
}

// GetType returns one type of the API's schema.
func (m *Mock) GetType(_ context.Context, apiID, name, format string) (*driver.Type, error) {
	if err := checkFormat(format); err != nil {
		return nil, err
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	ad.mu.RLock()
	defer ad.mu.RUnlock()

	s, def, err := ad.lookupType(name)
	if err != nil {
		return nil, err
	}

	out, err := m.typeOut(apiID, s, def, format)

	return &out, err
}

// lookupType finds a type in the stored schema; the caller holds ad.mu.
func (ad *apiData) lookupType(name string) (*gqlschema.Schema, *gqlschema.Definition, error) {
	if !ad.schemaSet {
		return nil, nil, notFound("Type %q not found: the API has no schema", name)
	}

	s, err := ad.parsed()
	if err != nil {
		return nil, nil, err
	}

	def, ok := s.Lookup(name)
	if !ok {
		return nil, nil, notFound("Type %q not found", name)
	}

	return s, def, nil
}

// UpdateType replaces one type's definition; the name cannot change.
func (m *Mock) UpdateType(_ context.Context, in *driver.TypeInput) (*driver.Type, error) {
	def, err := parseOneType(in)
	if err != nil {
		return nil, err
	}

	var s *gqlschema.Schema

	err = m.mutateSchema(in.APIID, func(ad *apiData, sc *gqlschema.Schema) error {
		if _, _, lerr := ad.lookupType(in.TypeName); lerr != nil {
			return lerr
		}

		if def.Name != in.TypeName {
			return badRequest("the definition declares type %q but the request targets %q", def.Name, in.TypeName)
		}

		for i := range sc.Definitions {
			if sc.Definitions[i].Name == in.TypeName {
				sc.Definitions[i] = *def
			}
		}

		s = sc

		return nil
	})
	if err != nil {
		return nil, err
	}

	out, err := m.typeOut(in.APIID, s, def, in.Format)

	return &out, err
}

// DeleteType removes a type, and the resolvers attached to it, from the schema.
func (m *Mock) DeleteType(_ context.Context, apiID, name string) error {
	return m.mutateSchema(apiID, func(ad *apiData, sc *gqlschema.Schema) error {
		if _, _, lerr := ad.lookupType(name); lerr != nil {
			return lerr
		}

		kept := sc.Definitions[:0]

		for i := range sc.Definitions {
			if sc.Definitions[i].Name != name {
				kept = append(kept, sc.Definitions[i])
			}
		}

		sc.Definitions = kept

		for k := range ad.resolvers {
			if ad.resolvers[k].TypeName == name {
				delete(ad.resolvers, k)
			}
		}

		return nil
	})
}

// ListTypes returns a page of the schema's types in definition order.
func (m *Mock) ListTypes(_ context.Context, apiID, format string, page driver.Page) ([]driver.Type, string, error) {
	if err := checkFormat(format); err != nil {
		return nil, "", err
	}

	if err := validatePage(page); err != nil {
		return nil, "", err
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, "", err
	}

	ad.mu.RLock()
	defer ad.mu.RUnlock()

	if !ad.schemaSet {
		return []driver.Type{}, "", nil
	}

	s, err := ad.parsed()
	if err != nil {
		return nil, "", err
	}

	start, end, next := paginate(len(s.Definitions), page)
	out := make([]driver.Type, 0, end-start)

	for i := start; i < end; i++ {
		t, terr := m.typeOut(apiID, s, &s.Definitions[i], format)
		if terr != nil {
			return nil, "", terr
		}

		out = append(out, t)
	}

	return out, next, nil
}
