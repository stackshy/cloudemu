// Package wafv2 provides an in-memory mock implementation of AWS WAFv2. It
// models WebACLs, IPSets, RuleGroups and RegexPatternSets partitioned by Scope
// (REGIONAL vs CLOUDFRONT), enforces optimistic-lock tokens on mutations, and
// stores rule/statement configuration verbatim so Get returns what Put wrote.
package wafv2

import (
	"regexp"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

// Compile-time check that Mock implements driver.WAFV2.
var _ driver.WAFV2 = (*Mock)(nil)

const maxTags = 200

// Mock is an in-memory implementation of AWS WAFv2. Resources are keyed by the
// composite (scope,id) so REGIONAL and CLOUDFRONT namespaces never collide.
//
// Stored items are never edited in place: writers go through editItem, which
// edits a clone under the item store's lock. Lock order: an item store (rule
// group, IP set, regex set) may be held while reading web ACLs (deleteGuarded
// checks references that way), so the web ACL store must never be held while
// reading any item store. Anything that reads items to compute capacity
// (webACLCapacity, checkRuleGroupFits) therefore runs before the edit, never
// inside it.
type Mock struct {
	webACLs  *memstore.Store[*webACLData]
	ipSets   *memstore.Store[*ipSetData]
	ruleGrps *memstore.Store[*ruleGroupData]
	regexes  *memstore.Store[*regexSetData]
	logCfgs  *memstore.Store[*loggingConfigData]

	assocMu sync.RWMutex
	// assoc maps a protected resource ARN to the web ACL ARN protecting it.
	assoc map[string]string

	policyMu sync.RWMutex
	// policies maps a rule-group ARN to its permission policy JSON.
	policies map[string]string

	apiKeyMu sync.RWMutex
	// apiKeys maps a composite (scope,apiKey) key to its stored summary.
	apiKeys map[string]driver.APIKeySummary

	// createMu serializes the name-uniqueness check and store insert across all
	// resource types so two concurrent same-(scope,name) creates can't both
	// succeed (the by-name scan and the Set below are otherwise not atomic).
	createMu sync.Mutex

	opts *config.Options
}

// validateScope allow-lists the WAFv2 Scope, rejecting any other value with
// WAFInvalidParameterException instead of silently storing it in an unreachable
// namespace.
func validateScope(scope string) error {
	switch scope {
	case driver.ScopeRegional, driver.ScopeCloudFront:
		return nil
	default:
		return invalidParameter("Scope must be REGIONAL or CLOUDFRONT, got %q", scope)
	}
}

const maxNameLen = 128

// namePattern is the WAFv2 Name constraint: word characters and hyphens.
var namePattern = regexp.MustCompile(`^[\w\-]+$`)

// validateName enforces the WAFv2 Name constraint (1-128 chars of [\w-]) so a
// raw name can never be spliced into an ARN with path separators or spaces.
func validateName(name string) error {
	if len(name) > maxNameLen || !namePattern.MatchString(name) {
		return invalidParameter("Name %q must be 1-%d characters matching ^[\\w\\-]+$", name, maxNameLen)
	}

	return nil
}

type webACLData struct {
	acl driver.WebACL
}

type ipSetData struct {
	set driver.IPSet
}

type ruleGroupData struct {
	grp driver.RuleGroup
}

type regexSetData struct {
	set driver.RegexPatternSet
}

// editItem runs fn on a clone of the item stored under k, under the store's
// lock; the clone replaces the stored item when fn succeeds.
func editItem[V any](s *memstore.Store[*V], k string, fn func(*V) error) error {
	found, err := s.Mutate(k, func(p **V) error { return fn(*p) })
	if !found {
		return nonexistent("resource %q not found", k)
	}

	return err
}

func (m *Mock) editWebACL(wd *webACLData, fn func(*webACLData) error) error {
	return editItem(m.webACLs, key(wd.acl.Scope, wd.acl.ID), fn)
}

func (m *Mock) editIPSet(sd *ipSetData, fn func(*ipSetData) error) error {
	return editItem(m.ipSets, key(sd.set.Scope, sd.set.ID), fn)
}

func (m *Mock) editRuleGroup(gd *ruleGroupData, fn func(*ruleGroupData) error) error {
	return editItem(m.ruleGrps, key(gd.grp.Scope, gd.grp.ID), fn)
}

func (m *Mock) editRegexSet(rd *regexSetData, fn func(*regexSetData) error) error {
	return editItem(m.regexes, key(rd.set.Scope, rd.set.ID), fn)
}

// New creates a new WAFv2 mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		webACLs:  memstore.New[*webACLData](),
		ipSets:   memstore.New[*ipSetData](),
		ruleGrps: memstore.New[*ruleGroupData](),
		regexes:  memstore.New[*regexSetData](),
		logCfgs:  memstore.New[*loggingConfigData](),
		assoc:    map[string]string{},
		policies: map[string]string{},
		apiKeys:  map[string]driver.APIKeySummary{},
		opts:     opts,
	}
}

// key composes the store key for a resource within a scope.
func key(scope, id string) string {
	return scope + "/" + id
}

// deleteGuarded enforces the WAFv2 delete preconditions shared by every resource
// type in one step under the item store's lock: the optimistic-lock token must
// match (WAFOptimisticLockException otherwise), then the item must not be in
// use (WAFAssociatedItemException otherwise). Only after both pass is the item
// removed. kind names the resource in error messages; fields returns the
// item's current lock token and its ARN; inUse reports whether the item is
// still associated with or referenced by another resource.
func deleteGuarded[V any](
	s *memstore.Store[*V], k, id, kind, lockToken string,
	fields func(*V) (token, arn string), inUse func(string) bool,
) error {
	var err error

	found := s.UpdateOrDelete(k, func(cur *V) (*V, bool) {
		token, arn := fields(cur)

		switch {
		case token != lockToken:
			err = staleLock("stale lock token for %s %q", kind, id)
		case inUse(arn):
			err = associated("%s %q is still in use by another resource", kind, id)
		default:
			return cur, false
		}

		return cur, true
	})
	if !found {
		return nonexistent("%s %q not found", kind, id)
	}

	return err
}

// newLockToken returns a fresh optimistic-lock token.
func newLockToken() string {
	return idgen.GenerateID("")
}

// cloudFrontARNRegion is the region segment of a CLOUDFRONT-scope WAFv2 ARN.
// WAFv2 manages CloudFront-scoped resources in us-east-1, so their ARNs are
// always anchored there regardless of the client's configured region.
const cloudFrontARNRegion = "us-east-1"

// arn builds a WAFv2 ARN. The resource segment carries the lowercase scope word
// ("regional" for REGIONAL, "global" for CLOUDFRONT) followed by <kind>/<name>/
// <id>. REGIONAL ARNs use the configured region; CLOUDFRONT ARNs are anchored in
// us-east-1 (where WAFv2 manages CloudFront), never the literal word "global".
func (m *Mock) arn(scope, kind, name, id string) string {
	region := m.opts.Region
	scopePath := "regional"

	if scope == driver.ScopeCloudFront {
		region = cloudFrontARNRegion
		scopePath = "global"
	}

	return idgen.AWSARN("wafv2", region, m.opts.AccountID, scopePath+"/"+kind+"/"+name+"/"+id)
}

func copyTags(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

func copyBytes(in []byte) []byte {
	if in == nil {
		return nil
	}

	return append([]byte(nil), in...)
}

func copyStrings(in []string) []string {
	if in == nil {
		return nil
	}

	return append([]string(nil), in...)
}
