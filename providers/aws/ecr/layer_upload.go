package ecr

import (
	"context"
	"regexp"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

var _ driver.LayerPusher = (*Mock)(nil)

const maxLayerDigests = 100

var layerDigestPattern = regexp.MustCompile(`^[a-zA-Z0-9\-_+.]+:[a-fA-F0-9]+$`)

func checkLayerDigestCount(digests []string) error {
	if len(digests) == 0 || len(digests) > maxLayerDigests {
		return errors.New(errors.InvalidArgument, "layerDigests must contain between 1 and 100 digests")
	}

	return nil
}

// FinishLayerUpload stores an upload as a layer. It refuses an upload without
// parts and a layer the repository already holds.
func (m *Mock) FinishLayerUpload(ctx context.Context, repository, uploadID string, digests []string) (string, error) {
	if err := checkLayerDigestCount(digests); err != nil {
		return "", err
	}

	size, err := m.LayerUploadStatus(ctx, repository, uploadID)
	if err != nil {
		return "", err
	}

	if size == 0 {
		return "", apiErrInvalidf("EmptyUploadException", "The layer upload is empty: no layer parts were uploaded for upload %s", uploadID)
	}

	digest := digests[0]
	if _, err = m.StatBlob(ctx, repository, digest); err == nil {
		return "", apiErrExistsf("LayerAlreadyExistsException", "The image layer already exists in the repository %s", repository)
	}

	if _, err = m.CompleteLayerUpload(ctx, repository, uploadID, digest, nil); err != nil {
		return "", err
	}

	return digest, nil
}

// CheckLayers reports which layers a repository holds.
func (m *Mock) CheckLayers(ctx context.Context, repository string, digests []string) ([]driver.LayerAvailability, error) {
	if err := checkLayerDigestCount(digests); err != nil {
		return nil, err
	}

	if _, err := m.MissingBlobs(ctx, repository, nil); err != nil {
		return nil, err
	}

	out := make([]driver.LayerAvailability, 0, len(digests))

	for _, d := range digests {
		layer := driver.LayerAvailability{Digest: d}

		switch {
		case d == "":
			layer.FailureCode, layer.FailureReason = "MissingLayerDigest", "The layer digest is missing."
		case !layerDigestPattern.MatchString(d):
			layer.FailureCode, layer.FailureReason = "InvalidLayerDigest", "The layer digest is not valid."
		default:
			size, err := m.StatBlob(ctx, repository, d)
			layer.Size, layer.Available = size, err == nil
		}

		out = append(out, layer)
	}

	return out, nil
}
