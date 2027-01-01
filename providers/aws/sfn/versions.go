package sfn

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

func (m *Mock) PublishStateMachineVersion(
	_ context.Context, arn, description string,
) (versionArn string, created time.Time, err error) {
	if _, err = m.getSM(arn); err != nil {
		return "", time.Time{}, err
	}

	now := m.now()

	err = m.editSM(arn, func(sm *driver.StateMachine) error {
		versionArn = publishLocked(sm, description, now)

		return nil
	})
	if err != nil {
		return "", time.Time{}, err
	}

	return versionArn, now, nil
}

func (m *Mock) ListStateMachineVersions(_ context.Context, arn string) ([]driver.Version, error) {
	sd, err := m.getSM(arn)
	if err != nil {
		return nil, err
	}

	return append([]driver.Version(nil), sd.sm.PublishedVersions...), nil
}

// splitVersionARN returns the state machine ARN of a version ARN
// ("<stateMachineArn>:<number>"), and false for any other ARN.
func splitVersionARN(arn string) (string, bool) {
	idx := strings.LastIndex(arn, ":")
	if idx < 0 || !validStateMachineARN(arn[:idx]) {
		return "", false
	}

	_, err := strconv.ParseUint(arn[idx+1:], 10, 64)

	return arn[:idx], err == nil
}

// describeVersion returns the state machine smArn as it was when versionArn was
// published.
func (m *Mock) describeVersion(smArn, versionArn string) (*driver.StateMachine, error) {
	sd, err := m.getSM(smArn)
	if err != nil {
		return nil, smNotFound(versionArn)
	}

	for i := range sd.sm.PublishedVersions {
		v := &sd.sm.PublishedVersions[i]
		if v.ARN != versionArn {
			continue
		}

		out := copySM(&sd.sm)
		out.ARN, out.Description, out.CreationDate = v.ARN, v.Description, v.CreationDate
		out.Definition, out.RoleArn, out.RevisionID = v.Definition, v.RoleArn, v.RevisionID
		out.LoggingConfigJSON, out.TracingConfigJSON, out.EncryptionCfgJSON = v.LoggingConfigJSON, v.TracingConfigJSON, v.EncryptionCfgJSON

		return &out, nil
	}

	return nil, smNotFound(versionArn)
}

// DeleteStateMachineVersion removes a published version. The version ARN is
// "<stateMachineArn>:<version>", so the parent state machine ARN is the ARN
// with the trailing ":<version>" segment stripped.
func (m *Mock) DeleteStateMachineVersion(_ context.Context, versionArn string) error {
	idx := strings.LastIndex(versionArn, ":")
	if idx < 0 {
		return invalidArn("%q is not a valid state machine version ARN", versionArn)
	}

	smArn := versionArn[:idx]

	if _, err := m.getSM(smArn); err != nil {
		return err
	}

	// A version an alias still routes to can't be deleted. Real SFN returns
	// ConflictException rather than silently orphaning the alias.
	if alias := m.aliasRoutingTo(versionArn); alias != "" {
		return conflict("state machine version %q is referenced by alias %q", versionArn, alias)
	}

	return m.editSM(smArn, func(sm *driver.StateMachine) error {
		kept := sm.PublishedVersions[:0]

		for _, v := range sm.PublishedVersions {
			if v.ARN != versionArn {
				kept = append(kept, v)
			}
		}

		sm.PublishedVersions = kept
		if sm.LatestVersionArn == versionArn {
			sm.LatestVersionArn = ""
		}

		return nil
	})
}

// aliasRoutingTo returns the ARN of an alias whose routing configuration
// references the given version ARN, or "" if none do.
func (m *Mock) aliasRoutingTo(versionArn string) string {
	for _, ad := range m.aliases.All() {
		for i := range ad.alias.Routing {
			if ad.alias.Routing[i].StateMachineVersionArn == versionArn {
				return ad.alias.ARN
			}
		}
	}

	return ""
}

func (m *Mock) getAlias(arn string) (*aliasData, error) {
	if !validStateMachineARN(arn) {
		return nil, invalidArn("%q is not a valid state machine alias ARN", arn)
	}

	ad, ok := m.aliases.Get(arn)
	if !ok {
		return nil, resourceNotFound(arn)
	}

	return ad, nil
}

// smNameFromVersionARN derives the state machine name from a version ARN
// ("<stateMachineArn>:<version>").
func smNameFromVersionARN(versionArn string) string {
	idx := strings.LastIndex(versionArn, ":")
	if idx < 0 {
		return ""
	}

	return smNameFromARN(versionArn[:idx])
}

func (m *Mock) CreateStateMachineAlias(
	_ context.Context, name, description string, routing []driver.RouteEntry,
) (arn string, created time.Time, err error) {
	if name == "" {
		return "", time.Time{}, invalidName("alias name is required")
	}

	if len(routing) == 0 {
		return "", time.Time{}, invalidName("alias routing configuration is required")
	}

	smName := smNameFromVersionARN(routing[0].StateMachineVersionArn)
	if smName == "" {
		return "", time.Time{}, invalidArn("%q is not a valid state machine version ARN",
			routing[0].StateMachineVersionArn)
	}

	if err := m.validateRouting(smName, routing); err != nil {
		return "", time.Time{}, err
	}

	arn = m.aliasARN(arnRegion(routing[0].StateMachineVersionArn, m.opts.Region), smName, name)
	now := m.now()
	alias := driver.Alias{
		ARN: arn, Name: name, Description: description,
		Routing: append([]driver.RouteEntry(nil), routing...), CreationDate: now, UpdateDate: now,
	}

	// Alias names are unique per state machine; reject a duplicate atomically.
	if !m.aliases.SetIfAbsent(arn, &aliasData{alias: alias}) {
		return "", time.Time{}, conflict("state machine alias %q already exists", name)
	}

	return arn, now, nil
}

// maxAliasRoutes is SFN's cap on routing entries in a state-machine alias.
const maxAliasRoutes = 2

// totalRouteWeight is the required sum of routing weights in an alias.
const totalRouteWeight = 100

// validateRouting checks alias routing against real SFN rules: at most two
// entries, weights summing to 100, and every referenced version must exist on
// the same state machine.
func (m *Mock) validateRouting(smName string, routing []driver.RouteEntry) error {
	if len(routing) > maxAliasRoutes {
		return validationErr("an alias routing configuration may reference at most %d versions", maxAliasRoutes)
	}

	var sum int32

	for i := range routing {
		if smNameFromVersionARN(routing[i].StateMachineVersionArn) != smName {
			return validationErr("all routing versions must belong to the same state machine")
		}

		sd, err := m.getSM(m.smARN(arnRegion(routing[i].StateMachineVersionArn, m.opts.Region), smName))
		if err != nil {
			return err
		}

		if !versionExists(sd, routing[i].StateMachineVersionArn) {
			return resourceNotFound(routing[i].StateMachineVersionArn)
		}

		sum += routing[i].Weight
	}

	if sum != totalRouteWeight {
		return validationErr("routing weights must sum to %d, got %d", totalRouteWeight, sum)
	}

	return nil
}

// versionExists reports whether a published version with the given ARN exists on
// the state machine.
func versionExists(sd *smData, versionArn string) bool {
	for i := range sd.sm.PublishedVersions {
		if sd.sm.PublishedVersions[i].ARN == versionArn {
			return true
		}
	}

	return false
}

func (m *Mock) DescribeStateMachineAlias(_ context.Context, arn string) (*driver.Alias, error) {
	ad, err := m.getAlias(arn)
	if err != nil {
		return nil, err
	}

	out := ad.alias
	out.Routing = append([]driver.RouteEntry(nil), ad.alias.Routing...)

	return &out, nil
}

func (m *Mock) UpdateStateMachineAlias(
	_ context.Context, arn, description string, routing []driver.RouteEntry,
) (time.Time, error) {
	if _, err := m.getAlias(arn); err != nil {
		return time.Time{}, err
	}

	now := m.now()

	found, _ := m.aliases.Mutate(arn, func(p **aliasData) error {
		alias := &(*p).alias

		if description != "" {
			alias.Description = description
		}

		if len(routing) > 0 {
			alias.Routing = append([]driver.RouteEntry(nil), routing...)
		}

		alias.UpdateDate = now

		return nil
	})
	if !found {
		return time.Time{}, resourceNotFound(arn)
	}

	return now, nil
}

func (m *Mock) DeleteStateMachineAlias(_ context.Context, arn string) error {
	if !validStateMachineARN(arn) {
		return invalidArn("%q is not a valid state machine alias ARN", arn)
	}

	m.aliases.Delete(arn)

	return nil
}

func (m *Mock) ListStateMachineAliases(_ context.Context, stateMachineArn string) ([]driver.Alias, error) {
	if _, err := m.getSM(stateMachineArn); err != nil {
		return nil, err
	}

	smName := smNameFromARN(stateMachineArn)
	all := m.aliases.SortedValues()
	out := make([]driver.Alias, 0, len(all))

	for _, ad := range all {
		alias := ad.alias

		// The alias ARN embeds the owning state machine name as its 4th
		// colon-separated tail segment (stateMachine:<name>:<alias>).
		if aliasOwnerName(alias.ARN) != smName {
			continue
		}

		alias.Routing = append([]driver.RouteEntry(nil), alias.Routing...)
		out = append(out, alias)
	}

	return out, nil
}

// aliasOwnerName extracts the owning state machine name from an alias ARN of
// shape arn:aws:states:<region>:<account>:stateMachine:<name>:<alias>.
func aliasOwnerName(aliasArn string) string {
	seg := strings.SplitN(aliasArn, ":", arnParts)
	if len(seg) != arnParts {
		return ""
	}

	rest := strings.TrimPrefix(seg[5], "stateMachine:")

	name, _, found := strings.Cut(rest, ":")
	if !found {
		return ""
	}

	return name
}
