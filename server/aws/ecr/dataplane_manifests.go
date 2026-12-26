package ecr

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/distribution"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// maxManifestBytes is ECR's manifest size limit (4 MiB).
const maxManifestBytes = 4 << 20

// manifestSchemaVersion is the only manifest schema ECR accepts on push.
const manifestSchemaVersion = 2

// Manifest media types the push path inspects.
const (
	mediaTypeDockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
	mediaTypeDockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
	mediaTypeOCIIndex       = "application/vnd.oci.image.index.v1+json"
)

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
func (m *manifestDoc) isIndex(mediaType string) bool {
	return mediaType == mediaTypeOCIIndex || mediaType == mediaTypeDockerList || len(m.Manifests) > 0
}

// serveManifest dispatches /v2/<name>/manifests/<reference>.
func (d *DataPlane) serveManifest(w http.ResponseWriter, r *http.Request, rt route) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		d.getManifest(w, r, rt)
	case http.MethodPut:
		d.putManifest(w, r, rt)
	case http.MethodDelete:
		d.deleteManifest(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

// getManifest serves GET and HEAD. GET is the image pull, so it goes through
// GetImage and records a RepositoryPullCount; HEAD only probes and does not.
// Accept is honored on pulls by digest, which get no conversion. Tag pulls
// serve the stored manifest as is: ECR converts it there (OCI and schema 2,
// and schema 2 to schema 1) when the client doesn't accept it; neither
// conversion is implemented.
func (d *DataPlane) getManifest(w http.ResponseWriter, r *http.Request, rt route) {
	if !validReference(rt.ref) {
		distribution.WriteError(w, http.StatusBadRequest, distribution.CodeManifestInvalid, "invalid manifest reference "+strconv.Quote(rt.ref))
		return
	}

	img, err := d.reg.LookupImage(r.Context(), rt.name, rt.ref)
	if err != nil {
		writeBackendErr(w, err)
		return
	}

	if digestPattern.MatchString(rt.ref) && !acceptsManifest(r.Header.Values(headerAccept), img.MediaType) {
		distribution.WriteError(w, http.StatusNotFound, distribution.CodeManifestUnknown, "manifest "+strconv.Quote(rt.ref)+
			" has media type "+strconv.Quote(img.MediaType)+", which is not accepted by the request")
		return
	}

	if r.Method == http.MethodGet {
		img, err = d.reg.GetImage(r.Context(), rt.name, rt.ref)
		if err != nil {
			writeBackendErr(w, err)
			return
		}
	}

	body := []byte(img.Manifest)

	h := w.Header()
	h.Set(headerContentType, img.MediaType)
	h.Set(headerContentDigest, img.Digest)
	h.Set(headerContentLength, strconv.Itoa(len(body)))
	h.Set(headerETag, `"`+img.Digest+`"`)
	w.WriteHeader(http.StatusOK)

	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

// acceptsManifest reports whether the Accept header values accept mediaType.
// No Accept header accepts any media type; an entry with q=0 is not accepted.
func acceptsManifest(acceptable []string, mediaType string) bool {
	sawEntry := false

	for _, header := range acceptable {
		for entry := range strings.SplitSeq(header, ",") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}

			sawEntry = true

			if acceptEntryMatches(entry, mediaType) {
				return true
			}
		}
	}

	return !sawEntry
}

// acceptEntryMatches reports whether one Accept entry matches mediaType.
func acceptEntryMatches(entry, mediaType string) bool {
	accepted, params, err := mime.ParseMediaType(entry)
	if err != nil {
		return false
	}

	if q, ok := params["q"]; ok {
		if weight, err := strconv.ParseFloat(q, 64); err != nil || weight == 0 {
			return false
		}
	}

	kind, _, _ := strings.Cut(mediaType, "/")

	return accepted == "*/*" || strings.EqualFold(accepted, mediaType) ||
		strings.EqualFold(accepted, kind+"/*")
}

// putManifest serves PUT, the last step of a push. The manifest must be a
// schema 2 image manifest or index whose referenced blobs (or child
// manifests) are already in the repository; it is stored under its sha256
// digest and, when the reference is a tag, tagged.
func (d *DataPlane) putManifest(w http.ResponseWriter, r *http.Request, rt route) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxManifestBytes+1))
	if err != nil {
		distribution.WriteError(w, http.StatusBadRequest, distribution.CodeManifestInvalid, "reading manifest: "+err.Error())
		return
	}

	if len(body) > maxManifestBytes {
		distribution.WriteError(w, http.StatusRequestEntityTooLarge, distribution.CodeSizeInvalid, "manifest exceeds the 4 MiB limit")
		return
	}

	if !d.createOnPush(w, r, rt.name) {
		return
	}

	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(body))

	tag, ok := pushTag(w, rt.ref, digest)
	if !ok {
		return
	}

	doc, mediaType, ok := parseManifest(w, r.Header.Get(headerContentType), body)
	if !ok {
		return
	}

	if !d.checkReferences(w, r, rt.name, doc, mediaType) {
		return
	}

	_, err = d.reg.PutImage(r.Context(), &crdriver.ImageManifest{
		Repository: rt.name, Tag: tag, Digest: digest, MediaType: mediaType,
		SizeBytes: layerBytes(doc), Layers: layerInfos(doc), Manifest: string(body),
	})
	// Re-pushing a manifest under the tag it already carries is a no-op for a
	// registry client, not the ImageAlreadyExistsException PutImage reports.
	if err != nil && !isException(err, excImageAlreadyExists) {
		writePutErr(w, err, rt.name, tag)
		return
	}

	h := w.Header()
	h.Set(headerLocation, v2Prefix+rt.name+manifestsMarker+digest)
	h.Set(headerContentDigest, digest)
	h.Set(headerContentLength, "0")
	w.WriteHeader(http.StatusCreated)
}

// writePutErr maps a PutImage failure. Moving a tag on an IMMUTABLE
// repository is TAG_INVALID with the message real ECR returns.
func writePutErr(w http.ResponseWriter, err error, repo, tag string) {
	if cerrors.IsFailedPrecondition(err) {
		distribution.WriteError(w, http.StatusBadRequest, distribution.CodeTagInvalid, "The image tag '"+tag+"' already exists in the '"+repo+
			"' repository and cannot be overwritten because the repository is immutable.")

		return
	}

	writeBackendErr(w, err)
}

// pushTag returns the tag a manifest PUT applies ("" for a push by digest),
// writing an error when the reference is neither a valid tag nor the
// manifest's own digest.
func pushTag(w http.ResponseWriter, reference, digest string) (string, bool) {
	if strings.Contains(reference, ":") {
		if reference != digest {
			distribution.WriteError(w, http.StatusBadRequest, distribution.CodeDigestInvalid,
				"manifest digest "+digest+" does not match the reference "+reference)

			return "", false
		}

		return "", true
	}

	if !tagPattern.MatchString(reference) {
		distribution.WriteError(w, http.StatusBadRequest, distribution.CodeTagInvalid, "invalid tag "+strconv.Quote(reference))
		return "", false
	}

	return reference, true
}

// parseManifest decodes a pushed manifest and resolves its media type: the
// Content-Type the client sent, else the document's own mediaType field. A
// document whose mediaType field disagrees with the Content-Type is refused.
func parseManifest(w http.ResponseWriter, contentType string, body []byte) (*manifestDoc, string, bool) {
	var doc manifestDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		distribution.WriteError(w, http.StatusBadRequest, distribution.CodeManifestInvalid, "manifest is not valid JSON: "+err.Error())
		return nil, "", false
	}

	if doc.SchemaVersion != manifestSchemaVersion {
		distribution.WriteError(w, http.StatusBadRequest, distribution.CodeManifestInvalid,
			fmt.Sprintf("unsupported manifest schemaVersion %d", doc.SchemaVersion))

		return nil, "", false
	}

	mediaType, _, _ := mime.ParseMediaType(contentType)
	if mediaType == "" || mediaType == "application/json" {
		mediaType = doc.MediaType
	}

	if doc.MediaType != "" && doc.MediaType != mediaType {
		distribution.WriteError(w, http.StatusBadRequest, distribution.CodeManifestInvalid,
			"manifest mediaType "+doc.MediaType+" does not match Content-Type "+mediaType)

		return nil, "", false
	}

	if mediaType == "" {
		mediaType = mediaTypeDockerManifest
	}

	return &doc, mediaType, true
}

// checkReferences refuses a manifest that references content the repository
// does not hold: an image manifest's config and layers must have been
// uploaded, and an index's child manifests pushed, first.
func (d *DataPlane) checkReferences(w http.ResponseWriter, r *http.Request, repo string, doc *manifestDoc, mediaType string) bool {
	if doc.isIndex(mediaType) {
		for _, child := range doc.Manifests {
			// LookupImage also resolves tags; an index names children by digest.
			if !digestPattern.MatchString(child.Digest) {
				distribution.WriteError(w, http.StatusBadRequest, distribution.CodeManifestInvalid,
					"index entry digest "+strconv.Quote(child.Digest)+" is not a sha256 digest")

				return false
			}

			if _, err := d.reg.LookupImage(r.Context(), repo, child.Digest); err != nil {
				return refuseReference(w, err, child.Digest)
			}
		}

		return true
	}

	if doc.Config == nil || doc.Config.Digest == "" {
		distribution.WriteError(w, http.StatusBadRequest, distribution.CodeManifestInvalid, "image manifest has no config descriptor")
		return false
	}

	missing, err := d.reg.MissingBlobs(r.Context(), repo, blobDigests(doc))
	if err != nil {
		writeBackendErr(w, err)
		return false
	}

	if len(missing) > 0 {
		distribution.WriteErrorDetail(w, http.StatusBadRequest, distribution.CodeManifestBlobUnknown,
			"blob "+missing[0]+" is not in the repository", digestDetail{Digest: missing[0]})

		return false
	}

	return true
}

// refuseReference writes the error for a missing child manifest; a missing
// repository is reported as such.
func refuseReference(w http.ResponseWriter, err error, digest string) bool {
	if isException(err, excImageNotFound) {
		distribution.WriteErrorDetail(w, http.StatusBadRequest, distribution.CodeManifestBlobUnknown,
			"manifest "+digest+" is not in the repository", digestDetail{Digest: digest})

		return false
	}

	writeBackendErr(w, err)

	return false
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

func layerInfos(doc *manifestDoc) []crdriver.LayerInfo {
	if len(doc.Layers) == 0 {
		return nil
	}

	out := make([]crdriver.LayerInfo, 0, len(doc.Layers))
	for _, l := range doc.Layers {
		out = append(out, crdriver.LayerInfo{Digest: l.Digest, SizeBytes: l.Size, MediaType: l.MediaType})
	}

	return out
}

// deleteManifest serves DELETE, which removes the image (by digest) or one
// of its tags (by tag), as BatchDeleteImage does.
func (d *DataPlane) deleteManifest(w http.ResponseWriter, r *http.Request, rt route) {
	if _, err := d.reg.LookupImage(r.Context(), rt.name, rt.ref); err != nil {
		writeBackendErr(w, err)
		return
	}

	// The repository and image were just found, so a NotFound here is the
	// manifest disappearing under a concurrent delete.
	if err := d.reg.DeleteImage(r.Context(), rt.name, rt.ref); err != nil {
		if cerrors.IsNotFound(err) {
			distribution.WriteError(w, http.StatusNotFound, distribution.CodeManifestUnknown, cerrors.Message(err))
			return
		}

		writeBackendErr(w, err)

		return
	}

	w.WriteHeader(http.StatusAccepted)
}

// validReference reports whether ref is a tag or a sha256 digest.
func validReference(ref string) bool {
	return tagPattern.MatchString(ref) || digestPattern.MatchString(ref)
}
