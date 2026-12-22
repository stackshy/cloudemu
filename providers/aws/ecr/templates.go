package ecr

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// Repository creation template limits and enums, from the ECR API reference.
const (
	templateRootPrefix     = "ROOT"
	maxTemplates           = 100
	maxTemplateDescription = 256
	maxTemplateRoleARN     = 2048
	maxTemplateLifecycle   = 30720
	maxTemplateRepoPolicy  = 10240
	maxExclusionFilters    = 5
	appliedForReplication  = "REPLICATION"
	appliedForPullThrough  = "PULL_THROUGH_CACHE"
	appliedForCreateOnPush = "CREATE_ON_PUSH"
	excTemplateExists      = "TemplateAlreadyExistsException"
	excTemplateNotFound    = "TemplateNotFoundException"
	excLimitExceeded       = "LimitExceededException"
	maxPrefixLength        = 256
)

var templatePrefixPattern = regexp.MustCompile(
	`^([a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)*/?|ROOT)$`)

// CreateRepositoryCreationTemplate stores a template. A prefix that is already
// taken (a trailing slash is implied, so "a" and "a/" are the same) is
// TemplateAlreadyExistsException.
func (m *Mock) CreateRepositoryCreationTemplate(
	_ context.Context, t *driver.RepositoryCreationTemplate,
) (driver.RepositoryCreationTemplate, error) {
	if err := validateTemplate(t); err != nil {
		return driver.RepositoryCreationTemplate{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := templateKey(t.Prefix)
	if _, ok := m.templates[key]; ok {
		return driver.RepositoryCreationTemplate{}, apiErrExistsf(excTemplateExists,
			"a repository creation template for prefix %q already exists", t.Prefix)
	}

	if len(m.templates) >= maxTemplates {
		return driver.RepositoryCreationTemplate{}, apiErrInvalidf(excLimitExceeded,
			"the maximum number of repository creation templates (%d) has been reached", maxTemplates)
	}

	now := m.opts.Clock.Now().UTC().Format(time.RFC3339)
	stored := copyTemplate(t)
	stored.CreatedAt, stored.UpdatedAt = now, now

	if stored.ImageTagMutability == "" {
		stored.ImageTagMutability = mutableTag
	}

	m.templates[key] = &stored

	return copyTemplate(&stored), nil
}

// DescribeRepositoryCreationTemplates returns the templates for prefixes (all
// when empty), ordered by prefix, with the owning registry id. A prefix with no
// template is simply absent from the result, as in real ECR.
func (m *Mock) DescribeRepositoryCreationTemplates(
	_ context.Context, prefixes []string,
) ([]driver.RepositoryCreationTemplate, string, error) {
	for _, p := range prefixes {
		if err := validateTemplatePrefix(p); err != nil {
			return nil, "", err
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	keys := make([]string, 0, len(m.templates))

	if len(prefixes) == 0 {
		for k := range m.templates {
			keys = append(keys, k)
		}
	} else {
		seen := map[string]bool{}

		for _, p := range prefixes {
			k := templateKey(p)
			if _, ok := m.templates[k]; !ok || seen[k] {
				continue
			}

			seen[k] = true

			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	out := make([]driver.RepositoryCreationTemplate, 0, len(keys))
	for _, k := range keys {
		out = append(out, copyTemplate(m.templates[k]))
	}

	return out, m.opts.AccountID, nil
}

// UpdateRepositoryCreationTemplate changes the supplied fields of the template
// for prefix and leaves the others as they were.
func (m *Mock) UpdateRepositoryCreationTemplate(
	_ context.Context, prefix string, upd *driver.RepositoryCreationTemplateUpdate,
) (driver.RepositoryCreationTemplate, error) {
	if err := validateTemplatePrefix(prefix); err != nil {
		return driver.RepositoryCreationTemplate{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cur, ok := m.templates[templateKey(prefix)]
	if !ok {
		return driver.RepositoryCreationTemplate{}, apiErrf(excTemplateNotFound,
			"no repository creation template for prefix %q", prefix)
	}

	next := copyTemplate(cur)
	applyTemplateUpdate(&next, upd)

	if err := validateTemplate(&next); err != nil {
		return driver.RepositoryCreationTemplate{}, err
	}

	next.UpdatedAt = m.opts.Clock.Now().UTC().Format(time.RFC3339)
	m.templates[templateKey(prefix)] = &next

	return copyTemplate(&next), nil
}

// DeleteRepositoryCreationTemplate removes the template for prefix and returns
// it.
func (m *Mock) DeleteRepositoryCreationTemplate(
	_ context.Context, prefix string,
) (driver.RepositoryCreationTemplate, error) {
	if err := validateTemplatePrefix(prefix); err != nil {
		return driver.RepositoryCreationTemplate{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := templateKey(prefix)

	cur, ok := m.templates[key]
	if !ok {
		return driver.RepositoryCreationTemplate{}, apiErrf(excTemplateNotFound,
			"no repository creation template for prefix %q", prefix)
	}

	delete(m.templates, key)

	return copyTemplate(cur), nil
}

// CreateRepositoryFromTemplate creates the repository name from the template
// whose prefix matches it for the given creation path (appliedFor is
// CREATE_ON_PUSH, PULL_THROUGH_CACHE or REPLICATION). Registry v2 pushes use it
// for a repository that does not exist yet. When no template applies it fails
// with RepositoryNotFoundException, which is what a push to a missing repository
// returns when create-on-push is not set up.
func (m *Mock) CreateRepositoryFromTemplate(ctx context.Context, name, appliedFor string) (*driver.Repository, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	tpl := m.matchTemplateLocked(name, appliedFor)
	if tpl == nil {
		return nil, apiErrf(excRepositoryNotFound, "repository %q not found", name)
	}

	if err := validateRepositoryName(name); err != nil {
		return nil, err
	}

	// ECR assumes the template's repository creation role to tag the repository
	// and to use a KMS key, so a template that needs either without a role
	// cannot create the repository.
	if usesTagsOrKMS(tpl) && tpl.CustomRoleARN == "" {
		return nil, errors.Newf(errors.PermissionDenied,
			"repository creation template %q uses repository tags or KMS encryption but has no repository creation role (customRoleArn)",
			tpl.Prefix)
	}

	repo, rd, err := m.createRepositoryLocked(ctx, driver.RepositoryConfig{
		Name:               name,
		Tags:               tpl.ResourceTags,
		ImageTagMutability: tpl.ImageTagMutability,
		Encryption:         tpl.Encryption,
	})
	if err != nil {
		if errors.IsAlreadyExists(err) {
			existing, _ := m.repos.Get(name)
			info := existing.info

			return &info, nil
		}

		return nil, err
	}

	rd.repoPolicy = tpl.RepositoryPolicy

	if tpl.LifecyclePolicy != "" {
		rd.policy = &driver.LifecyclePolicy{Document: tpl.LifecyclePolicy}
	}

	return repo, nil
}

// matchTemplateLocked returns the template with the longest prefix covering name
// that lists appliedFor, falling back to ROOT. m.mu must be held.
func (m *Mock) matchTemplateLocked(name, appliedFor string) *driver.RepositoryCreationTemplate {
	var (
		best    *driver.RepositoryCreationTemplate
		bestLen = -1
	)

	for key, t := range m.templates {
		if !hasTag(t.AppliedFor, appliedFor) {
			continue
		}

		n := -1

		switch {
		case key == templateRootPrefix:
			n = 0
		case strings.HasPrefix(name, key+"/"):
			n = len(key)
		}

		if n > bestLen {
			best, bestLen = t, n
		}
	}

	if best == nil {
		return nil
	}

	cp := copyTemplate(best)

	return &cp
}

func templateKey(prefix string) string {
	if prefix == templateRootPrefix {
		return prefix
	}

	return strings.TrimSuffix(prefix, "/")
}

func validateTemplatePrefix(prefix string) error {
	if prefix == "" || len(prefix) > maxPrefixLength || !templatePrefixPattern.MatchString(prefix) {
		return errors.Newf(errors.InvalidArgument,
			"invalid repository creation template prefix %q; it must match %s", prefix, templatePrefixPattern.String())
	}

	return nil
}

func validateTemplate(t *driver.RepositoryCreationTemplate) error {
	if err := validateTemplatePrefix(t.Prefix); err != nil {
		return err
	}

	if len(t.AppliedFor) == 0 {
		return errors.New(errors.InvalidArgument, "appliedFor must list at least one of REPLICATION, PULL_THROUGH_CACHE, CREATE_ON_PUSH")
	}

	for _, a := range t.AppliedFor {
		if a != appliedForReplication && a != appliedForPullThrough && a != appliedForCreateOnPush {
			return errors.Newf(errors.InvalidArgument,
				"invalid appliedFor value %q; expected one of REPLICATION, PULL_THROUGH_CACHE, CREATE_ON_PUSH", a)
		}
	}

	return validateTemplateFields(t)
}

func validateTemplateFields(t *driver.RepositoryCreationTemplate) error {
	if len(t.Description) > maxTemplateDescription {
		return errors.Newf(errors.InvalidArgument, "description must be at most %d characters", maxTemplateDescription)
	}

	if len(t.CustomRoleARN) > maxTemplateRoleARN {
		return errors.Newf(errors.InvalidArgument, "customRoleArn must be at most %d characters", maxTemplateRoleARN)
	}

	if len(t.LifecyclePolicy) > maxTemplateLifecycle {
		return errors.Newf(errors.InvalidArgument, "lifecyclePolicy must be at most %d characters", maxTemplateLifecycle)
	}

	if len(t.RepositoryPolicy) > maxTemplateRepoPolicy {
		return errors.Newf(errors.InvalidArgument, "repositoryPolicy must be at most %d characters", maxTemplateRepoPolicy)
	}

	if t.ImageTagMutability != "" && !validTagMutability(t.ImageTagMutability) {
		return errors.Newf(errors.InvalidArgument,
			"invalid imageTagMutability %q; expected one of MUTABLE, IMMUTABLE, "+
				"IMMUTABLE_WITH_EXCLUSION, MUTABLE_WITH_EXCLUSION", t.ImageTagMutability)
	}

	if n := len(t.ImageTagMutabilityExclusionFilters); n > maxExclusionFilters {
		return errors.Newf(errors.InvalidArgument,
			"imageTagMutabilityExclusionFilters must have at most %d entries", maxExclusionFilters)
	}

	if t.Encryption != nil {
		if _, _, err := resolveEncryption(t.Encryption, "us-east-1", "000000000000", "template"); err != nil {
			return err
		}
	}

	return nil
}

func applyTemplateUpdate(t *driver.RepositoryCreationTemplate, u *driver.RepositoryCreationTemplateUpdate) {
	if u.Description != nil {
		t.Description = *u.Description
	}

	if u.AppliedFor != nil {
		t.AppliedFor = append([]string(nil), u.AppliedFor...)
	}

	if u.ImageTagMutability != nil {
		t.ImageTagMutability = *u.ImageTagMutability
	}

	if u.ImageTagMutabilityExclusionFilters != nil {
		t.ImageTagMutabilityExclusionFilters = append([]driver.TagMutabilityExclusionFilter(nil), u.ImageTagMutabilityExclusionFilters...)
	}

	if u.Encryption != nil {
		enc := *u.Encryption
		t.Encryption = &enc
	}

	if u.ResourceTags != nil {
		t.ResourceTags = copyTags(u.ResourceTags)
	}

	if u.RepositoryPolicy != nil {
		t.RepositoryPolicy = *u.RepositoryPolicy
	}

	if u.LifecyclePolicy != nil {
		t.LifecyclePolicy = *u.LifecyclePolicy
	}

	if u.CustomRoleARN != nil {
		t.CustomRoleARN = *u.CustomRoleARN
	}
}

func copyTemplate(t *driver.RepositoryCreationTemplate) driver.RepositoryCreationTemplate {
	out := *t
	out.AppliedFor = append([]string(nil), t.AppliedFor...)
	out.ImageTagMutabilityExclusionFilters = append([]driver.TagMutabilityExclusionFilter(nil), t.ImageTagMutabilityExclusionFilters...)
	out.ResourceTags = copyTags(t.ResourceTags)

	if t.Encryption != nil {
		enc := *t.Encryption
		out.Encryption = &enc
	}

	return out
}

func usesTagsOrKMS(t *driver.RepositoryCreationTemplate) bool {
	return len(t.ResourceTags) > 0 || (t.Encryption != nil && (t.Encryption.Type == encryptionKMS || t.Encryption.Type == encryptionKMSDSSE))
}
