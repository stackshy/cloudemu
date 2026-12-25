package ecr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// severityOrder is the order DescribeImageScanFindings lists findings in, most
// severe first.
var severityOrder = []string{sevCritical, sevHigh, sevMedium, sevLow, sevInformational} //nolint:gochecknoglobals // read-only table.

// Severity names, and the arithmetic that spreads a digest hash over synthetic
// CVE ids and package versions.
const (
	sevCritical      = "CRITICAL"
	sevHigh          = "HIGH"
	sevMedium        = "MEDIUM"
	sevLow           = "LOW"
	sevInformational = "INFORMATIONAL"

	fixYes = "YES"
	fixNo  = "NO"

	firstCVEYear = 2018
	cveYearSpan  = 7
	cveBase      = 1000
	cveSpan      = 48000
	majorSpan    = 3
	minorSpan    = 10
	patchSpan    = 20
	hashShift16  = 16
	hashShift8   = 8
)

// scanKey identifies one image's scan settle window.
func scanKey(repository, digest string) string { return repository + "@" + digest }

// ImageScanFindings returns the findings of an image's scan. It is the
// DescribeImageScanFindings payload: BASIC scanning lists findings[], ENHANCED
// scanning (the registry scan type) lists enhancedFindings[]. The findings are
// deterministic: derived from the image digest, and exactly as many per
// severity as the scan's findingSeverityCounts say. While the scan is
// IN_PROGRESS no findings are returned.
func (m *Mock) ImageScanFindings(ctx context.Context, repository, reference string) (*driver.ImageScanFindings, error) {
	scan, err := m.GetImageScanResults(ctx, repository, reference)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	enhanced := m.registryScan != nil && m.registryScan.ScanType == scanTypeEnhanced
	region := m.opts.Region
	account := m.opts.AccountID

	var img driver.ImageDetail

	if rd, ok := m.repos.Get(repository); ok {
		if found := findImage(rd, scan.Digest); found != nil {
			img = found.detail
		}
	}
	m.mu.Unlock()

	out := &driver.ImageScanFindings{
		Status:   scan.Status,
		Digest:   scan.Digest,
		Tags:     img.Tags,
		Enhanced: enhanced,
	}

	if scan.Status != scanStatusComplete {
		out.Description = "The scan is in progress."

		return out, nil
	}

	out.CompletedAt = scan.CompletedAt
	out.SourceUpdated = scan.CompletedAt
	out.SeverityCounts = scan.FindingCounts

	if enhanced {
		out.EnhancedFindings = syntheticEnhancedFindings(scan, &img, region, account)
	} else {
		out.Findings = syntheticFindings(scan)
	}

	return out, nil
}

// findingID derives a stable CVE id and package number for the i-th finding of
// a severity in an image.
func findingID(digest, severity string, i int) (cve string, n uint32) {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d", digest, severity, i)))
	n = uint32(h[0])<<hashShift16 | uint32(h[1])<<hashShift8 | uint32(h[2])
	year := firstCVEYear + int(h[3])%cveYearSpan

	return fmt.Sprintf("CVE-%d-%d", year, cveBase+n%cveSpan), n
}

// pkgVersion derives a package version from a finding hash.
func pkgVersion(n uint32) string {
	return fmt.Sprintf("%d.%d.%d", 1+n%majorSpan, n%minorSpan, n%patchSpan)
}

var findingPackages = []string{ //nolint:gochecknoglobals // read-only table.
	"openssl", "zlib", "glibc", "curl", "libxml2", "busybox", "libcrypto3", "expat",
}

var severityScore = map[string]float64{ //nolint:gochecknoglobals // read-only table.
	sevCritical: 9.8, sevHigh: 7.5, sevMedium: 5.3, sevLow: 3.1, sevInformational: 0,
}

func syntheticFindings(scan *driver.ScanResult) []driver.ScanFinding {
	var out []driver.ScanFinding

	for _, sev := range severityOrder {
		for i := 0; i < scan.FindingCounts[sev]; i++ {
			cve, n := findingID(scan.Digest, sev, i)
			pkg := findingPackages[int(n)%len(findingPackages)]
			ver := pkgVersion(n)

			out = append(out, driver.ScanFinding{
				Name:        cve,
				Description: fmt.Sprintf("A %s severity vulnerability was found in %s %s.", lowerSeverity(sev), pkg, ver),
				URI:         "https://nvd.nist.gov/vuln/detail/" + cve,
				Severity:    sev,
				Attributes: map[string]string{
					"package_name":    pkg,
					"package_version": ver,
					"CVE_ID":          cve,
					"CVSS2_SCORE":     fmt.Sprintf("%.1f", severityScore[sev]),
					"CVSS2_VECTOR":    "AV:N/AC:L/Au:N/C:P/I:P/A:P",
				},
			})
		}
	}

	return out
}

func lowerSeverity(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}

	return string(b)
}

func syntheticEnhancedFindings(scan *driver.ScanResult, img *driver.ImageDetail, region, account string) []driver.EnhancedScanFinding {
	var out []driver.EnhancedScanFinding

	for _, sev := range severityOrder {
		for i := 0; i < scan.FindingCounts[sev]; i++ {
			cve, n := findingID(scan.Digest, sev, i)
			pkg := findingPackages[int(n)%len(findingPackages)]
			ver := pkgVersion(n)
			sum := sha256.Sum256([]byte(scan.Digest + cve))

			fix := fixNo
			fixed := ""

			if n%2 == 0 {
				fix, fixed = fixYes, pkgVersion(n+1)
			}

			out = append(out, driver.EnhancedScanFinding{
				AWSAccountID:      account,
				Description:       fmt.Sprintf("A %s severity vulnerability was found in %s %s.", lowerSeverity(sev), pkg, ver),
				FindingARN:        fmt.Sprintf("arn:aws:inspector2:%s:%s:finding/%s", region, account, hex.EncodeToString(sum[:16])),
				FirstObservedAt:   scan.CompletedAt,
				LastObservedAt:    scan.CompletedAt,
				UpdatedAt:         scan.CompletedAt,
				Severity:          sev,
				Status:            "ACTIVE",
				Title:             cve + " - " + pkg,
				Type:              "PACKAGE_VULNERABILITY",
				FixAvailable:      fix,
				ExploitAvailable:  "NO",
				Score:             severityScore[sev],
				VulnerabilityID:   cve,
				VulnerabilityURL:  "https://nvd.nist.gov/vuln/detail/" + cve,
				Source:            "NVD",
				ReferenceURLs:     []string{"https://nvd.nist.gov/vuln/detail/" + cve},
				PackageName:       pkg,
				PackageVersion:    ver,
				PackageManager:    "OS",
				FixedInVersion:    fixed,
				Architecture:      "ARM64",
				Remediation:       "Upgrade " + pkg + " to a fixed version.",
				ImageDigest:       scan.Digest,
				ImageTags:         img.Tags,
				ImagePushedAt:     img.PushedAt,
				RepositoryName:    scan.Repository,
				RegistryAccountID: account,
			})
		}
	}

	sort.SliceStable(out, func(a, b int) bool { return out[a].Score > out[b].Score })

	return out
}

// recordPull stamps the image's last recorded pull time (DescribeImages
// lastRecordedPullTime).
func (m *Mock) recordPull(repository, digest string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return
	}

	now := m.opts.Clock.Now().UTC().Format(time.RFC3339)

	_, _ = rd.images.Mutate(digest, func(p **imageData) error {
		(*p).detail.LastPulledAt = now

		return nil
	})
}

// lifecyclePreview is the most recent lifecycle policy preview of a repository.
type lifecyclePreview struct {
	text    string
	results []driver.LifecyclePreviewResult
}

// StartLifecyclePolicyPreview evaluates the repository's lifecycle policy (or
// override) and records the result. Real ECR runs the preview asynchronously, so
// the returned status is IN_PROGRESS; the preview is COMPLETE once its settle
// window has elapsed. Starting a preview while one is still running is
// LifecyclePolicyPreviewInProgressException.
func (m *Mock) StartLifecyclePolicyPreview(
	_ context.Context, repository string, override *driver.LifecyclePolicy,
) (text, status string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.opts.Clock.Now()

	if m.previewWindows.State(repository, now, scanStatusComplete) == scanStatusInProgress {
		return "", "", apiErrInvalidf("LifecyclePolicyPreviewInProgressException",
			"a lifecycle policy preview is already in progress for repository %q", repository)
	}

	results, text, err := m.previewLocked(repository, override)
	if err != nil {
		return "", "", err
	}

	m.previews[repository] = &lifecyclePreview{text: text, results: results}
	m.previewWindows.Begin(repository, scanStatusInProgress, now, m.opts.SettleDuration(settle.DefaultLifecyclePreviewSettle))

	return text, scanStatusInProgress, nil
}

// GetLifecyclePolicyPreview returns the latest preview of a repository with its
// current status. The results are empty until the preview is COMPLETE.
func (m *Mock) GetLifecyclePolicyPreview(
	_ context.Context, repository string,
) (results []driver.LifecyclePreviewResult, text, status string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, rerr := m.repoLocked(repository); rerr != nil {
		return nil, "", "", rerr
	}

	p, ok := m.previews[repository]
	if !ok {
		return nil, "", "", apiErrf("LifecyclePolicyPreviewNotFoundException",
			"no lifecycle policy preview found for repository %q; call StartLifecyclePolicyPreview first", repository)
	}

	status = m.previewWindows.State(repository, m.opts.Clock.Now(), scanStatusComplete)
	if status != scanStatusComplete {
		return nil, p.text, status, nil
	}

	return append([]driver.LifecyclePreviewResult(nil), p.results...), p.text, status, nil
}
