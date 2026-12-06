package appsync

import (
	"context"
	"errors"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/gqlschema"
	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

const schemaCreated = "Successfully created schema."

// StartSchemaCreation parses and validates an SDL document and, when it is
// valid, makes it the API's schema. AppSync builds schemas asynchronously, so
// the call itself reports PROCESSING; GetSchemaCreationStatus then reports
// SUCCESS, or FAILED with the reason (a failed schema leaves the previous one
// in place).
func (m *Mock) StartSchemaCreation(_ context.Context, apiID string, definition []byte) (string, error) {
	if strings.TrimSpace(string(definition)) == "" {
		return "", badRequest("definition is required")
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return "", err
	}

	text := string(definition)

	ad.mu.Lock()
	defer ad.mu.Unlock()

	if err = checkSchema(text); err != nil {
		ad.schemaStatus = driver.SchemaStatus{Status: driver.SchemaFailed, Details: err.Error()}

		return driver.SchemaProcessing, nil
	}

	ad.schemaSDL = text
	ad.schemaSet = true
	ad.schemaStatus = driver.SchemaStatus{Status: driver.SchemaSuccess, Details: schemaCreated}

	return driver.SchemaProcessing, nil
}

func checkSchema(text string) error {
	s, err := gqlschema.Parse(text)
	if err != nil {
		return err
	}

	return gqlschema.Validate(s)
}

// GetSchemaCreationStatus reports the outcome of the latest schema creation.
func (m *Mock) GetSchemaCreationStatus(_ context.Context, apiID string) (*driver.SchemaStatus, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	ad.mu.RLock()
	defer ad.mu.RUnlock()

	out := ad.schemaStatus
	if out.Status == "" {
		out = driver.SchemaStatus{Status: driver.SchemaNotApplicable, Details: "Schema creation has not been started."}
	}

	return &out, nil
}

// GetIntrospectionSchema returns the stored schema as SDL or as the JSON
// result of an introspection query.
func (m *Mock) GetIntrospectionSchema(_ context.Context, apiID, format string) ([]byte, error) {
	if err := checkFormat(format); err != nil {
		return nil, err
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	ad.mu.RLock()
	defer ad.mu.RUnlock()

	if !ad.schemaSet {
		return nil, notFound("GraphQL schema not found for API %s", apiID)
	}

	if format == driver.FormatSDL {
		return []byte(ad.schemaSDL), nil
	}

	s, err := ad.parsed()
	if err != nil {
		return nil, err
	}

	return gqlschema.IntrospectionJSON(s)
}

func checkFormat(format string) error {
	if format != driver.FormatSDL && format != driver.FormatJSON {
		return badRequest("1 validation error detected: Value '%s' at 'format' failed to satisfy constraint: "+
			"Member must satisfy enum value set: [SDL, JSON]", format)
	}

	return nil
}

// parsed returns the parsed stored schema; the caller holds ad.mu.
func (ad *apiData) parsed() (*gqlschema.Schema, error) {
	s, err := gqlschema.Parse(ad.schemaSDL)
	if err != nil {
		return nil, errors.Join(badRequest("stored schema is unreadable"), err)
	}

	return s, nil
}
