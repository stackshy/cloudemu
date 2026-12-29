package ecr

import (
	"encoding/json"
	"mime"
	"regexp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// manifestSchemaVersion is the only manifest schema ECR accepts on push.
const manifestSchemaVersion = 2

// Manifest media types the push path inspects.
const (
	mediaTypeDockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
	mediaTypeDockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
	mediaTypeOCIIndex       = "application/vnd.oci.image.index.v1+json"
)

// manifestDigestPattern is the only digest algorithm ECR accepts.
var manifestDigestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// descriptor is an OCI content descriptor: the digest, size and media type of
// a referenced blob or manifest.
type descriptor struct {
	MediaType string   `json:"mediaType"`
	Digest    string   `json:"digest"`
	Size      int64    `json:"size"`
	URLs      []string `json:"urls,omitempty"`
}

// manifestDoc is the part of an image manifest or image index the registry
// reads: an image manifest names a config and layers, an index names other
// manifests.
type manifestDoc struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Config        *descriptor  `json:"config"`
	Layers        []descriptor `json:"layers"`
	Manifests     []descriptor `json:"manifests"`
}

// isIndex reports whether the document is an image index (manifest list).
func (d *manifestDoc) isIndex(mediaType string) bool {
	return mediaType == mediaTypeOCIIndex || mediaType == mediaTypeDockerList || len(d.Manifests) > 0
}

// readPushLocked checks a manifest pushed over the registry v2 protocol: it must
// be a schema 2 image manifest or index whose blobs (or child manifests) the
// repository holds. It returns a copy with the fields read from the document.
// m.mu must be held.
func (m *Mock) readPushLocked(push *driver.ImageManifest) (*driver.ImageManifest, error) {
	doc, mediaType, err := parseManifest(push.MediaType, []byte(push.Manifest))
	if err != nil {
		return nil, err
	}

	if doc.isIndex(mediaType) {
		err = m.checkChildManifestsLocked(push.Repository, doc)
	} else {
		err = m.checkImageBlobsLocked(push.Repository, doc)
	}

	if err != nil {
		return nil, err
	}

	img := *push
	img.MediaType, img.SizeBytes, img.Layers = mediaType, layerBytes(doc), layerInfos(doc)

	return &img, nil
}

// parseManifest decodes a pushed manifest and resolves its media type: the
// Content-Type the client sent, else the document's own mediaType field. A
// document whose mediaType field disagrees with the Content-Type is refused.
func parseManifest(contentType string, body []byte) (*manifestDoc, string, error) {
	var doc manifestDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, "", cerrors.New(cerrors.InvalidArgument, "manifest is not valid JSON: "+err.Error())
	}

	if doc.SchemaVersion != manifestSchemaVersion {
		return nil, "", cerrors.Newf(cerrors.InvalidArgument, "unsupported manifest schemaVersion %d", doc.SchemaVersion)
	}

	mediaType, _, _ := mime.ParseMediaType(contentType)
	if mediaType == "" || mediaType == "application/json" {
		mediaType = doc.MediaType
	}

	if doc.MediaType != "" && doc.MediaType != mediaType {
		return nil, "", cerrors.New(cerrors.InvalidArgument, "manifest mediaType "+doc.MediaType+" does not match Content-Type "+mediaType)
	}

	if mediaType == "" {
		mediaType = mediaTypeDockerManifest
	}

	return &doc, mediaType, nil
}

// checkChildManifestsLocked refuses an index whose child manifests were not
// pushed first. m.mu must be held.
func (m *Mock) checkChildManifestsLocked(repository string, doc *manifestDoc) error {
	for _, child := range doc.Manifests {
		// findImage also resolves tags; an index names children by digest.
		if !manifestDigestPattern.MatchString(child.Digest) {
			return cerrors.Newf(cerrors.InvalidArgument, "index entry digest %q is not a sha256 digest", child.Digest)
		}

		rd, err := m.repoLocked(repository)
		if err != nil {
			return err
		}

		if findImage(rd, child.Digest) == nil {
			return missingReference("manifest", child.Digest)
		}
	}

	return nil
}

// checkImageBlobsLocked refuses an image manifest whose config and layers were
// not uploaded first. m.mu must be held.
func (m *Mock) checkImageBlobsLocked(repository string, doc *manifestDoc) error {
	if doc.Config == nil || doc.Config.Digest == "" {
		return cerrors.New(cerrors.InvalidArgument, "image manifest has no config descriptor")
	}

	missing, err := m.missingBlobsLocked(repository, blobDigests(doc))
	if err != nil {
		return err
	}

	if len(missing) > 0 {
		return missingReference("blob", missing[0])
	}

	return nil
}

func missingReference(kind, digest string) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ECRReasonManifestBlobUnknown,
		"%s %s is not in the repository", kind, digest).WithDetails(driver.MissingReference{Digest: digest})
}

// blobDigests returns the config and layer digests an image manifest needs in
// the repository. Foreign layers (served from their own URLs) are skipped.
func blobDigests(doc *manifestDoc) []string {
	out := []string{doc.Config.Digest}

	for _, l := range doc.Layers {
		if len(l.URLs) == 0 {
			out = append(out, l.Digest)
		}
	}

	return out
}

// layerBytes is the image size ECR reports: the sum of the layer sizes.
func layerBytes(doc *manifestDoc) int64 {
	var total int64
	for _, l := range doc.Layers {
		total += l.Size
	}

	return total
}

func layerInfos(doc *manifestDoc) []driver.LayerInfo {
	if len(doc.Layers) == 0 {
		return nil
	}

	out := make([]driver.LayerInfo, 0, len(doc.Layers))
	for _, l := range doc.Layers {
		out = append(out, driver.LayerInfo{Digest: l.Digest, SizeBytes: l.Size, MediaType: l.MediaType})
	}

	return out
}
