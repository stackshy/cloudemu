package ecr

import (
	"context"
	"net/http"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// imageScanRequest is the shared request shape for StartImageScan and
// DescribeImageScanFindings.
type imageScanRequest struct {
	RepositoryName string          `json:"repositoryName"`
	ImageID        imageIdentifier `json:"imageId"`
}

type imageIdentifier struct {
	ImageTag    string `json:"imageTag,omitempty"`
	ImageDigest string `json:"imageDigest,omitempty"`
}

// reference resolves the image identifier to the tag or digest the driver keys
// on (tag preferred, as in the ECR SDK).
func (id imageIdentifier) reference() string {
	if id.ImageTag != "" {
		return id.ImageTag
	}

	return id.ImageDigest
}

func (id imageIdentifier) response() map[string]any {
	m := map[string]any{}
	if id.ImageTag != "" {
		m["imageTag"] = id.ImageTag
	}

	if id.ImageDigest != "" {
		m["imageDigest"] = id.ImageDigest
	}

	return m
}

func (h *Handler) startImageScan(w http.ResponseWriter, r *http.Request) {
	var req imageScanRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	res, err := h.registry.StartImageScan(r.Context(), req.RepositoryName, req.ImageID.reference())
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		keyRegistryID:     h.registryIDFor(r, req.RepositoryName),
		keyRepositoryName: req.RepositoryName,
		keyImageID:        req.ImageID.response(),
		"imageScanStatus": map[string]any{keyStatus: res.Status},
	})
}

func (h *Handler) describeImageScanFindings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		imageScanRequest
		MaxResults int    `json:"maxResults"`
		NextToken  string `json:"nextToken"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	resp := map[string]any{
		keyRegistryID:     h.registryIDFor(r, req.RepositoryName),
		keyRepositoryName: req.RepositoryName,
		keyImageID:        req.ImageID.response(),
	}

	finder, ok := h.registry.(scanFindingsProvider)
	if !ok {
		res, err := h.registry.GetImageScanResults(r.Context(), req.RepositoryName, req.ImageID.reference())
		if err != nil {
			writeErr(w, err)
			return
		}

		resp["imageScanStatus"] = map[string]any{keyStatus: res.Status}
		resp["imageScanFindings"] = map[string]any{keySeverityCounts: res.FindingCounts}
		wire.WriteJSON(w, resp)

		return
	}

	res, err := finder.ImageScanFindings(r.Context(), req.RepositoryName, req.ImageID.reference())
	if err != nil {
		writeErr(w, err)
		return
	}

	resp["imageScanStatus"] = scanStatusJSON(res)
	if res.Digest != "" {
		resp["imageId"] = imageIdentifier{ImageDigest: res.Digest, ImageTag: req.ImageID.ImageTag}.response()
	}

	if res.Status != statusComplete {
		wire.WriteJSON(w, resp)
		return
	}

	findings := map[string]any{
		keySeverityCounts:              res.SeverityCounts,
		"imageScanCompletedAt":         epochSeconds(res.CompletedAt),
		"vulnerabilitySourceUpdatedAt": epochSeconds(res.SourceUpdated),
	}

	if err := h.pageFindings(findings, res, req.MaxResults, req.NextToken, resp); err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, err.Error()))
		return
	}

	resp["imageScanFindings"] = findings
	wire.WriteJSON(w, resp)
}

// scanFindingsProvider is the AWS-specific DescribeImageScanFindings surface
// that returns the individual findings, not just the severity counts.
type scanFindingsProvider interface {
	ImageScanFindings(ctx context.Context, repository, reference string) (*crdriver.ImageScanFindings, error)
}

func scanStatusJSON(res *crdriver.ImageScanFindings) map[string]any {
	out := map[string]any{keyStatus: res.Status}
	if res.Description != "" {
		out["description"] = res.Description
	} else if res.Status == statusComplete {
		out["description"] = "The scan was completed successfully."
	}

	return out
}

// reportPage pages the findings of one image in the order of its report. The
// report of an image never changes, so the position is the place in it.
func reportPage[T any](findings []T, token string, maxResults int) (pagination.Page[T], error) {
	places := make([]int, len(findings))
	for i := range places {
		places[i] = i
	}

	page, err := pagination.KeyedPage(places,
		func(i int) []string { return []string{pagination.IntPosition(int64(i))} }, pagination.Ascending, token, maxResults)
	out := pagination.Page[T]{NextPageToken: page.NextPageToken, HasMore: page.HasMore}

	for _, i := range page.Items {
		out.Items = append(out.Items, findings[i])
	}

	return out, err
}

// pageFindings adds one page of basic findings or enhanced findings to
// findings, and the nextToken to resp.
func (*Handler) pageFindings(
	findings map[string]any, res *crdriver.ImageScanFindings, maxResults int, token string, resp map[string]any,
) error {
	if res.Enhanced {
		page, err := reportPage(res.EnhancedFindings, token, maxResults)
		if err != nil {
			return err
		}

		out := make([]map[string]any, 0, len(page.Items))
		for i := range page.Items {
			out = append(out, enhancedFindingJSON(&page.Items[i]))
		}

		findings["enhancedFindings"] = out

		if page.NextPageToken != "" {
			resp["nextToken"] = page.NextPageToken
		}

		return nil
	}

	page, err := reportPage(res.Findings, token, maxResults)
	if err != nil {
		return err
	}

	out := make([]map[string]any, 0, len(page.Items))

	for i := range page.Items {
		f := &page.Items[i]
		keys := make([]string, 0, len(f.Attributes))

		for k := range f.Attributes {
			keys = append(keys, k)
		}

		sort.Strings(keys)

		attrs := make([]map[string]string, 0, len(keys))
		for _, k := range keys {
			attrs = append(attrs, map[string]string{"key": k, keyValue: f.Attributes[k]})
		}

		out = append(out, map[string]any{
			keyName: f.Name, keyDescription: f.Description, "uri": f.URI, keySeverity: f.Severity, "attributes": attrs,
		})
	}

	findings["findings"] = out

	if page.NextPageToken != "" {
		resp["nextToken"] = page.NextPageToken
	}

	return nil
}

func enhancedFindingJSON(f *crdriver.EnhancedScanFinding) map[string]any {
	image := map[string]any{
		"imageHash": f.ImageDigest, keyImageTags: f.ImageTags, "pushedAt": epochSeconds(f.ImagePushedAt),
		"registry": f.RegistryAccountID, keyRepositoryName: f.RepositoryName, "architecture": f.Architecture,
		"platform": "ALPINE_LINUX",
	}

	pkg := map[string]any{
		keyName: f.PackageName, keyVersion: f.PackageVersion, "packageManager": f.PackageManager,
		"epoch": f.Epoch, "arch": f.Architecture,
	}
	if f.FixedInVersion != "" {
		pkg["fixedInVersion"] = f.FixedInVersion
	}

	return map[string]any{
		"awsAccountId": f.AWSAccountID, keyDescription: f.Description, "findingArn": f.FindingARN,
		"firstObservedAt": epochSeconds(f.FirstObservedAt), "lastObservedAt": epochSeconds(f.LastObservedAt),
		"updatedAt": epochSeconds(f.UpdatedAt), keySeverity: f.Severity, keyStatus: f.Status, "title": f.Title,
		keyType: f.Type, "fixAvailable": f.FixAvailable, "exploitAvailable": f.ExploitAvailable, keyScore: f.Score,
		"scoreDetails": map[string]any{keyCVSS: map[string]any{
			keyScore: f.Score, "scoreSource": f.Source, keyVersion: cvssVersion,
			keyScoringVector: cvssVector,
		}},
		"packageVulnerabilityDetails": map[string]any{
			"vulnerabilityId": f.VulnerabilityID, keySource: f.Source, "sourceUrl": f.VulnerabilityURL,
			"referenceUrls": f.ReferenceURLs, "vulnerablePackages": []map[string]any{pkg},
			keyCVSS: []map[string]any{{"baseScore": f.Score, keyScoringVector: cvssVector,
				keySource: f.Source, keyVersion: cvssVersion}},
		},
		"remediation": map[string]any{"recommendation": map[string]any{"text": f.Remediation, "url": f.VulnerabilityURL}},
		"resources": []map[string]any{{
			"id": f.ImageDigest, keyType: "AWS_ECR_CONTAINER_IMAGE",
			"details": map[string]any{"awsEcrContainerImage": image},
		}},
	}
}

// registryIDFor returns the owning registryId (real ECR echoes it on every
// image-scanning response), or "" if the repository lookup fails, which
// cannot happen here since StartImageScan/GetImageScanResults above already
// succeeded against the same repository.
func (h *Handler) registryIDFor(r *http.Request, repositoryName string) string {
	repo, err := h.registry.GetRepository(r.Context(), repositoryName)
	if err != nil {
		return ""
	}

	return repo.RegistryID
}
