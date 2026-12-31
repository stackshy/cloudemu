package identity

import iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"

// definedTags is OCI's namespaced tag map. A compartment keeps
// its tags; the other resources answer with none.
type definedTags map[string]map[string]string

// createPrincipalBody is the request body of CreateUser and CreateGroup.
type createPrincipalBody struct {
	CompartmentID string            `json:"compartmentId"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	FreeformTags  map[string]string `json:"freeformTags"`
}

// updateBody is the request body of UpdateUser, UpdateGroup and
// UpdateCompartment.
type updateBody struct {
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	FreeformTags map[string]string `json:"freeformTags"`
	DefinedTags  definedTags       `json:"definedTags"`
}

// identityUpdate maps the request body onto the driver's update struct.
func (b *updateBody) identityUpdate() iamdriver.OCIUpdate {
	return iamdriver.OCIUpdate{
		Name:         b.Name,
		Description:  b.Description,
		FreeformTags: b.FreeformTags,
		DefinedTags:  b.DefinedTags,
	}
}

// principalResource is OCI's User and Group response shape.
type principalResource struct {
	ID             string            `json:"id"`
	CompartmentID  string            `json:"compartmentId"`
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	TimeCreated    string            `json:"timeCreated"`
	LifecycleState string            `json:"lifecycleState"`
	FreeformTags   map[string]string `json:"freeformTags"`
	DefinedTags    definedTags       `json:"definedTags"`
}

// createMembershipBody is the request body of AddUserToGroup.
type createMembershipBody struct {
	UserID  string `json:"userId"`
	GroupID string `json:"groupId"`
}

// membershipResource is OCI's UserGroupMembership response shape.
type membershipResource struct {
	ID             string `json:"id"`
	CompartmentID  string `json:"compartmentId"`
	UserID         string `json:"userId"`
	GroupID        string `json:"groupId"`
	TimeCreated    string `json:"timeCreated"`
	LifecycleState string `json:"lifecycleState"`
}

// createDynamicGroupBody is the request body of CreateDynamicGroup.
type createDynamicGroupBody struct {
	CompartmentID string            `json:"compartmentId"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	MatchingRule  string            `json:"matchingRule"`
	FreeformTags  map[string]string `json:"freeformTags"`
}

// updateDynamicGroupBody is the request body of UpdateDynamicGroup. OCI does
// not rename a dynamic group, so the body carries no name. The pointers tell
// an absent field, which is left alone, from an explicit "", which clears the
// description (terraform-provider-oci sends one) and is refused for the rule.
type updateDynamicGroupBody struct {
	Description  *string           `json:"description"`
	MatchingRule *string           `json:"matchingRule"`
	FreeformTags map[string]string `json:"freeformTags"`
}

// dynamicGroupUpdate maps the request body onto the driver's update struct.
func (b *updateDynamicGroupBody) dynamicGroupUpdate() iamdriver.OCIDynamicGroupUpdate {
	return iamdriver.OCIDynamicGroupUpdate{
		Description:  b.Description,
		MatchingRule: b.MatchingRule,
		FreeformTags: b.FreeformTags,
	}
}

// dynamicGroupResource is OCI's DynamicGroup response shape.
type dynamicGroupResource struct {
	ID             string            `json:"id"`
	CompartmentID  string            `json:"compartmentId"`
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	MatchingRule   string            `json:"matchingRule"`
	TimeCreated    string            `json:"timeCreated"`
	LifecycleState string            `json:"lifecycleState"`
	FreeformTags   map[string]string `json:"freeformTags"`
	DefinedTags    definedTags       `json:"definedTags"`
}

// createPolicyBody is the request body of CreatePolicy. versionDate is an
// optional YYYY-MM-DD date.
type createPolicyBody struct {
	CompartmentID string            `json:"compartmentId"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Statements    []string          `json:"statements"`
	VersionDate   string            `json:"versionDate"`
	FreeformTags  map[string]string `json:"freeformTags"`
}

// updatePolicyBody is the request body of UpdatePolicy. An absent or null
// versionDate leaves the stored one alone, as OCI updates treat any omitted
// field; an empty string clears it. That split is this emulator's reading:
// the SDKs and Terraform send the field only when they set a date.
type updatePolicyBody struct {
	Description  string            `json:"description"`
	Statements   []string          `json:"statements"`
	VersionDate  *string           `json:"versionDate"`
	FreeformTags map[string]string `json:"freeformTags"`
}

// policyUpdate maps the request body onto the driver's update struct.
func (b *updatePolicyBody) policyUpdate() iamdriver.OCIPolicyUpdate {
	return iamdriver.OCIPolicyUpdate{
		Description:  b.Description,
		Statements:   b.Statements,
		VersionDate:  b.VersionDate,
		FreeformTags: b.FreeformTags,
	}
}

// policyResource is OCI's Policy response shape. versionDate is a YYYY-MM-DD
// date, or null when the policy has none, as OCI returns it.
type policyResource struct {
	ID             string            `json:"id"`
	CompartmentID  string            `json:"compartmentId"`
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	Statements     []string          `json:"statements"`
	TimeCreated    string            `json:"timeCreated"`
	VersionDate    *string           `json:"versionDate"`
	LifecycleState string            `json:"lifecycleState"`
	FreeformTags   map[string]string `json:"freeformTags"`
	DefinedTags    definedTags       `json:"definedTags"`
}

// createCompartmentBody is the request body of CreateCompartment, where
// compartmentId names the parent.
type createCompartmentBody struct {
	CompartmentID string            `json:"compartmentId"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	FreeformTags  map[string]string `json:"freeformTags"`
	DefinedTags   definedTags       `json:"definedTags"`
}

// compartmentResource is OCI's Compartment response shape.
type compartmentResource struct {
	ID             string            `json:"id"`
	CompartmentID  string            `json:"compartmentId"`
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	TimeCreated    string            `json:"timeCreated"`
	LifecycleState string            `json:"lifecycleState"`
	IsAccessible   bool              `json:"isAccessible"`
	FreeformTags   map[string]string `json:"freeformTags"`
	DefinedTags    definedTags       `json:"definedTags"`
}

func toPrincipalResource(p *iamdriver.OCIPrincipalInfo) principalResource {
	return principalResource{
		ID:             p.ID,
		CompartmentID:  p.CompartmentID,
		Name:           p.Name,
		Description:    p.Description,
		TimeCreated:    p.TimeCreated,
		LifecycleState: p.LifecycleState,
		FreeformTags:   nonNilTags(p.FreeformTags),
		DefinedTags:    definedTags{},
	}
}

func toMembershipResource(m *iamdriver.OCIMembershipInfo) membershipResource {
	return membershipResource{
		ID:             m.ID,
		CompartmentID:  m.CompartmentID,
		UserID:         m.UserID,
		GroupID:        m.GroupID,
		TimeCreated:    m.TimeCreated,
		LifecycleState: m.LifecycleState,
	}
}

func toDynamicGroupResource(dg *iamdriver.OCIDynamicGroupInfo) dynamicGroupResource {
	return dynamicGroupResource{
		ID:             dg.ID,
		CompartmentID:  dg.CompartmentID,
		Name:           dg.Name,
		Description:    dg.Description,
		MatchingRule:   dg.MatchingRule,
		TimeCreated:    dg.TimeCreated,
		LifecycleState: dg.LifecycleState,
		FreeformTags:   nonNilTags(dg.FreeformTags),
		DefinedTags:    definedTags{},
	}
}

func toPolicyResource(p *iamdriver.OCIStatementPolicyInfo) policyResource {
	return policyResource{
		ID:             p.ID,
		CompartmentID:  p.CompartmentID,
		Name:           p.Name,
		Description:    p.Description,
		Statements:     p.Statements,
		TimeCreated:    p.TimeCreated,
		VersionDate:    nullableString(p.VersionDate),
		LifecycleState: p.LifecycleState,
		FreeformTags:   nonNilTags(p.FreeformTags),
		DefinedTags:    definedTags{},
	}
}

// definedOrEmpty keeps the tag map an object rather than null on the wire.
func definedOrEmpty(tags definedTags) definedTags {
	if tags == nil {
		return definedTags{}
	}

	return tags
}

func toCompartmentResource(c *iamdriver.OCICompartmentInfo) compartmentResource {
	return compartmentResource{
		ID:             c.ID,
		CompartmentID:  c.ParentID,
		Name:           c.Name,
		Description:    c.Description,
		TimeCreated:    c.TimeCreated,
		LifecycleState: c.LifecycleState,
		IsAccessible:   true,
		FreeformTags:   nonNilTags(c.FreeformTags),
		DefinedTags:    definedOrEmpty(c.DefinedTags),
	}
}

// nonNilTags keeps the tag map an object rather than null on the wire.
func nonNilTags(tags map[string]string) map[string]string {
	if tags == nil {
		return map[string]string{}
	}

	return tags
}

// nullableString maps an empty value to JSON null, which is how OCI reports an
// unset optional field such as a policy's versionDate.
func nullableString(s string) *string {
	if s == "" {
		return nil
	}

	return &s
}
