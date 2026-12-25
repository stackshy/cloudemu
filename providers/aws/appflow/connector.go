package appflow

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

const (
	// connectorPageSize and maxConnectorPageSize bound a page of connectors.
	connectorPageSize    = 20
	maxConnectorPageSize = 100

	maxLabelLen       = 256
	maxDescriptionLen = 1024
	maxLambdaArnLen   = 512
	// clientTokenTTL is how long AppFlow remembers a client token.
	clientTokenTTL = 8 * time.Hour
	// maxListedProfiles caps the profiles named in an in-use error.
	maxListedProfiles = 10
)

var (
	labelPattern       = regexp.MustCompile(`^[a-zA-Z0-9][\w!@#.-]+$`)
	lambdaArnPattern   = regexp.MustCompile(`^arn:aws[\w-]*:lambda:[^:]+:\d+:function:.+$`)
	descriptionPattern = regexp.MustCompile(`^[\s\w/!@#+=.-]*$`)
)

// connectorRecord is a registered custom connector plus the client token that
// registered it.
type connectorRecord struct {
	Config      driver.ConnectorConfiguration
	ClientToken string `json:",omitempty"`
}

func (r *connectorRecord) lambdaArn() string {
	if r.Config.ProvisioningConfig == nil || r.Config.ProvisioningConfig.Lambda == nil {
		return ""
	}

	return r.Config.ProvisioningConfig.Lambda.LambdaArn
}

// copyConnector returns an alias-free copy of a connector.
func copyConnector(c *driver.ConnectorConfiguration) driver.ConnectorConfiguration {
	// The type is plain JSON data, so a round trip is a faithful deep copy.
	b, err := json.Marshal(c)
	if err != nil {
		return *c
	}

	var out driver.ConnectorConfiguration
	if json.Unmarshal(b, &out) != nil {
		return *c
	}

	return out
}

func (m *Mock) connectorARN(label string) string {
	return idgen.AWSARN("appflow", m.opts.Region, m.opts.AccountID, "connector/"+label)
}

func validateLabel(label string) error {
	if len(label) > maxLabelLen || !labelPattern.MatchString(label) {
		return validation("invalid connectorLabel: %q", label)
	}

	return nil
}

func validateLambdaArn(arn string) error {
	if len(arn) > maxLambdaArnLen || !lambdaArnPattern.MatchString(arn) {
		return validation("invalid lambdaArn: %q", arn)
	}

	return nil
}

func validateDescription(description string) error {
	if len(description) > maxDescriptionLen || !descriptionPattern.MatchString(description) {
		return validation("invalid description")
	}

	return nil
}

func validateRegistration(in *driver.RegisterConnectorInput) error {
	if in.ProvisioningType != "" && in.ProvisioningType != driver.ProvisioningTypeLambda {
		return validation("invalid connectorProvisioningType: %q", in.ProvisioningType)
	}

	if err := validateLabel(in.ConnectorLabel); err != nil {
		return err
	}

	if err := validateLambdaArn(in.LambdaArn); err != nil {
		return err
	}

	return validateDescription(in.Description)
}

// RegisterConnector registers a Lambda-based custom connector under a label. The
// function is asked to describe the connector. Repeating a call with its client
// token returns the first registration; a label in use yields a ConflictException.
func (m *Mock) RegisterConnector(ctx context.Context, in *driver.RegisterConnectorInput) (string, error) {
	if err := validateRegistration(in); err != nil {
		return "", err
	}

	if arn, done, err := m.existingRegistration(in); done {
		return arn, err
	}

	cfg, err := m.describeCustomConnector(ctx, in.LambdaArn)
	if err != nil {
		return "", err
	}

	cfg.ConnectorArn = m.connectorARN(in.ConnectorLabel)
	cfg.ConnectorLabel = in.ConnectorLabel
	cfg.ConnectorDescription = in.Description
	cfg.RegisteredAt = m.now()
	cfg.RegisteredBy = m.createdBy()

	if !m.connectors.SetIfAbsent(in.ConnectorLabel, connectorRecord{Config: cfg, ClientToken: in.ClientToken}) {
		arn, _, err := m.existingRegistration(in)

		return arn, err
	}

	return cfg.ConnectorArn, nil
}

// existingRegistration resolves a registration whose label is already taken: the
// same call repeated with its token succeeds again, anything else conflicts.
func (m *Mock) existingRegistration(in *driver.RegisterConnectorInput) (arn string, done bool, err error) {
	cur, ok := m.connectors.Get(in.ConnectorLabel)
	if !ok {
		return "", false, nil
	}

	repeated := in.ClientToken != "" && cur.ClientToken == in.ClientToken &&
		m.now().Sub(cur.Config.RegisteredAt) < clientTokenTTL &&
		cur.lambdaArn() == in.LambdaArn && cur.Config.ConnectorDescription == in.Description
	if repeated {
		return cur.Config.ConnectorArn, true, nil
	}

	return "", true, conflict("connector %s already exists", in.ConnectorLabel)
}

// UpdateConnectorRegistration points a connector at another function, or re-reads
// the description of the current one.
func (m *Mock) UpdateConnectorRegistration(ctx context.Context, in *driver.UpdateConnectorRegistrationInput) (string, error) {
	if err := validateLabel(in.ConnectorLabel); err != nil {
		return "", err
	}

	if in.Description != nil {
		if err := validateDescription(*in.Description); err != nil {
			return "", err
		}
	}

	cur, ok := m.connectors.Get(in.ConnectorLabel)
	if !ok {
		return "", notFound("connector %s not found", in.ConnectorLabel)
	}

	lambdaArn := cur.lambdaArn()

	if in.LambdaArn != "" {
		if err := validateLambdaArn(in.LambdaArn); err != nil {
			return "", err
		}

		lambdaArn = in.LambdaArn
	}

	cfg, err := m.describeCustomConnector(ctx, lambdaArn)
	if err != nil {
		return "", err
	}

	ok = m.connectors.Update(in.ConnectorLabel, func(r connectorRecord) connectorRecord {
		cfg.ConnectorArn = r.Config.ConnectorArn
		cfg.ConnectorLabel = r.Config.ConnectorLabel
		cfg.ConnectorDescription = r.Config.ConnectorDescription
		cfg.RegisteredAt = r.Config.RegisteredAt
		cfg.RegisteredBy = r.Config.RegisteredBy

		if in.Description != nil {
			cfg.ConnectorDescription = *in.Description
		}

		r.Config = cfg

		return r
	})
	if !ok {
		return "", notFound("connector %s not found", in.ConnectorLabel)
	}

	return cfg.ConnectorArn, nil
}

// UnregisterConnector removes a custom connector. One that connector profiles use
// yields a ConflictException unless forceDelete is set.
func (m *Mock) UnregisterConnector(_ context.Context, label string, forceDelete bool) error {
	if label == "" {
		return validation("connectorLabel is required")
	}

	if !m.connectors.Has(label) {
		return notFound("connector %s not found", label)
	}

	if users := m.profilesOfConnector(label); len(users) > 0 && !forceDelete {
		return conflict("Conflict executing request: Connector: %s is associated with one or more connector profiles. "+
			"If you still want to delete it, then make delete request with forceDelete flag as true. "+
			"Some of the associated connector profiles are: [%s]",
			label, strings.Join(users[:min(len(users), maxListedProfiles)], ", "))
	}

	if !m.connectors.Delete(label) {
		return notFound("connector %s not found", label)
	}

	return nil
}

// profilesOfConnector names the connector profiles that use a custom connector.
func (m *Mock) profilesOfConnector(label string) []string {
	var names []string

	profiles := m.profiles.SortedValues()
	for i := range profiles {
		if profiles[i].ConnectorType == driver.ConnectorTypeCustom && profiles[i].ConnectorLabel == label {
			names = append(names, profiles[i].ConnectorProfileName)
		}
	}

	return names
}

// connectorPage applies the page size rules of the connector lists.
func connectorPage(all []driver.ConnectorConfiguration, page driver.Page) ([]driver.ConnectorConfiguration, string, error) {
	if page.MaxResults < 0 || page.MaxResults > maxConnectorPageSize {
		return nil, "", validation("maxResults must be between 1 and %d", maxConnectorPageSize)
	}

	if page.MaxResults == 0 {
		page.MaxResults = connectorPageSize
	}

	start, end, next := paginate(len(all), page)

	return all[start:end], next, nil
}

// ListConnectors lists the custom connectors registered in the account.
func (m *Mock) ListConnectors(_ context.Context, page driver.Page) ([]driver.ConnectorConfiguration, string, error) {
	stored := m.connectors.SortedValues()

	all := make([]driver.ConnectorConfiguration, 0, len(stored))
	for i := range stored {
		all = append(all, copyConnector(&stored[i].Config))
	}

	return connectorPage(all, page)
}

// DescribeConnectors describes the connectors AppFlow provides, optionally only
// those of the given types.
func (*Mock) DescribeConnectors(_ context.Context, connectorTypes []string,
	page driver.Page) ([]driver.ConnectorConfiguration, string, error) {
	for _, t := range connectorTypes {
		if _, ok := builtinConnector(t); !ok && t != driver.ConnectorTypeCustom {
			return nil, "", validation("invalid connectorTypes value: %q", t)
		}
	}

	all := builtinConnectors()
	if len(connectorTypes) > 0 {
		all = slices.DeleteFunc(all, func(c driver.ConnectorConfiguration) bool {
			return !slices.Contains(connectorTypes, c.ConnectorType)
		})
	}

	return connectorPage(all, page)
}

// DescribeConnector describes one connector: an AppFlow-provided one by its type,
// or a registered custom connector by its label.
func (m *Mock) DescribeConnector(_ context.Context, connectorType, label string) (*driver.ConnectorConfiguration, error) {
	if connectorType != driver.ConnectorTypeCustom {
		c, ok := builtinConnector(connectorType)
		if !ok {
			return nil, validation("invalid connectorType: %q", connectorType)
		}

		return &c, nil
	}

	if label == "" {
		return nil, validation("connectorLabel is required for connectorType %s", driver.ConnectorTypeCustom)
	}

	rec, ok := m.connectors.Get(label)
	if !ok {
		return nil, notFound("connector %s not found", label)
	}

	out := copyConnector(&rec.Config)

	return &out, nil
}
