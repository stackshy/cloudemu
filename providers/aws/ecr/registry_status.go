package ecr

import (
	"context"
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

const (
	replicationComplete    = "COMPLETE"
	filterPrefixMatch      = "PREFIX_MATCH"
	scanFrequencyOnPush    = "SCAN_ON_PUSH"
	scanFrequencyManual    = "MANUAL"
	scanFailureNotFound    = "REPOSITORY_NOT_FOUND"
	maxBatchScanRepos      = 25
	upstreamDockerHub      = "docker-hub"
	upstreamGitHub         = "github-container-registry"
	upstreamGitLab         = "gitlab-container-registry"
	upstreamAzureContainer = "azure-container-registry"
)

// DescribeImageReplicationStatus reports, per replication destination whose
// rule covers the repository, whether the image reached it. Replication in the
// emulator is immediate, so every destination is COMPLETE. With no replication
// configuration the list is empty.
func (m *Mock) DescribeImageReplicationStatus(
	_ context.Context, repository, reference string,
) ([]driver.ImageReplicationStatus, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, err := m.repoLocked(repository)
	if err != nil {
		return nil, "", err
	}

	img := findImage(rd, reference)
	if img == nil {
		return nil, "", apiErrf(excImageNotFound, "image %q not found in repository %q", reference, repository)
	}

	out := []driver.ImageReplicationStatus{}

	if m.replication == nil {
		return out, img.detail.Digest, nil
	}

	for i := range m.replication.Rules {
		rule := &m.replication.Rules[i]
		if !replicationRuleCovers(rule, repository) {
			continue
		}

		for _, d := range rule.Destinations {
			out = append(out, driver.ImageReplicationStatus{Region: d.Region, RegistryID: d.RegistryID, Status: replicationComplete})
		}
	}

	return out, img.detail.Digest, nil
}

func replicationRuleCovers(rule *driver.ReplicationRule, repository string) bool {
	if len(rule.RepositoryFilters) == 0 {
		return true
	}

	for _, f := range rule.RepositoryFilters {
		if f.FilterType == filterPrefixMatch && strings.HasPrefix(repository, f.Filter) {
			return true
		}
	}

	return false
}

// BatchGetRepositoryScanningConfiguration returns the effective scanning
// configuration of up to 25 repositories. A repository that does not exist is
// reported in the failures list, not as an error. The frequency comes from the
// first registry scanning rule whose filters cover the repository, else
// SCAN_ON_PUSH when the repository scans on push, else MANUAL.
func (m *Mock) BatchGetRepositoryScanningConfiguration(
	_ context.Context, names []string,
) ([]driver.RepositoryScanningConfiguration, []driver.RepositoryScanningConfigurationFailure, error) {
	if len(names) == 0 || len(names) > maxBatchScanRepos {
		return nil, nil, errors.Newf(errors.InvalidArgument, "repositoryNames must contain between 1 and %d names", maxBatchScanRepos)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	configs := []driver.RepositoryScanningConfiguration{}
	failures := []driver.RepositoryScanningConfigurationFailure{}

	for _, name := range names {
		rd, ok := m.repos.Get(name)
		if !ok {
			failures = append(failures, driver.RepositoryScanningConfigurationFailure{
				RepositoryName: name, FailureCode: scanFailureNotFound,
				FailureReason: "The repository " + name + " was not found.",
			})

			continue
		}

		cfg := driver.RepositoryScanningConfiguration{
			RepositoryARN: rd.info.Arn, RepositoryName: name, ScanOnPush: rd.scanOnPush,
			ScanFrequency: scanFrequencyManual, AppliedScanFilters: []driver.ScanningRepositoryFilter{},
		}

		if rd.scanOnPush {
			cfg.ScanFrequency = scanFrequencyOnPush
		}

		if rule := m.matchScanRuleLocked(name); rule != nil {
			cfg.ScanFrequency = rule.ScanFrequency
			cfg.ScanOnPush = rule.ScanFrequency == scanFrequencyOnPush || rule.ScanFrequency == "CONTINUOUS_SCAN"
			cfg.AppliedScanFilters = append(cfg.AppliedScanFilters, rule.RepositoryFilters...)
		}

		configs = append(configs, cfg)
	}

	return configs, failures, nil
}

func (m *Mock) matchScanRuleLocked(name string) *driver.RegistryScanningRule {
	if m.registryScan == nil {
		return nil
	}

	for i := range m.registryScan.Rules {
		rule := &m.registryScan.Rules[i]

		for _, f := range rule.RepositoryFilters {
			if wildcardMatch(f.Filter, name) {
				return rule
			}
		}
	}

	return nil
}

// wildcardMatch matches name against a filter where "*" stands for any run of
// characters (ECR scanning filters, unlike globs, let "*" cross "/").
func wildcardMatch(filter, name string) bool {
	parts := strings.Split(filter, "*")
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}

	re, err := regexp.Compile("^" + strings.Join(parts, ".*") + "$")

	return err == nil && re.MatchString(name)
}

// ValidatePullThroughCacheRule checks a stored rule. Upstreams that need
// credentials (Docker Hub, GitHub, GitLab, Azure) are invalid without a
// credentialArn; the others (ECR, ECR Public, Kubernetes, Quay) are valid.
func (m *Mock) ValidatePullThroughCacheRule(_ context.Context, prefix string) (driver.PullThroughCacheRuleValidation, error) {
	if err := validatePullThroughPrefix(ptcPrefixField, prefix, true); err != nil {
		return driver.PullThroughCacheRuleValidation{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	rule, ok := m.pullThrough[prefix]
	if !ok {
		return driver.PullThroughCacheRuleValidation{}, apiErrf(excPullThroughRuleNotFound,
			"no pull through cache rule found for the prefix %q", prefix)
	}

	out := driver.PullThroughCacheRuleValidation{Rule: *rule, IsValid: true}

	switch rule.UpstreamRegistry {
	case upstreamDockerHub, upstreamGitHub, upstreamGitLab, upstreamAzureContainer:
		if rule.CredentialARN == "" {
			out.IsValid = false
			out.Failure = "Unable to authenticate with the upstream registry: no credentials were provided for " +
				rule.UpstreamRegistry + "."
		}
	}

	return out, nil
}
