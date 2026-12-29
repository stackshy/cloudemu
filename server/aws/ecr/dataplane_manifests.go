package ecr

import (
	"crypto/sha256"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/distribution"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// maxManifestBytes is ECR's manifest size limit (4 MiB).
const maxManifestBytes = 4 << 20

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
		writeBackendErr(w, cerrors.New(cerrors.InvalidArgument, "invalid manifest reference "+strconv.Quote(rt.ref)))
		return
	}

	img, err := d.reg.LookupImage(r.Context(), rt.name, rt.ref)
	if err != nil {
		writeBackendErr(w, err)
		return
	}

	if digestPattern.MatchString(rt.ref) && !acceptsManifest(r.Header.Values(headerAccept), img.MediaType) {
		writeBackendErr(w, cerrors.NewReason(cerrors.NotFound, distribution.CodeManifestUnknown, "manifest "+strconv.Quote(rt.ref)+
			" has media type "+strconv.Quote(img.MediaType)+", which is not accepted by the request"))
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
		writeBackendErr(w, cerrors.New(cerrors.InvalidArgument, "reading manifest: "+err.Error()))
		return
	}

	if len(body) > maxManifestBytes {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, distribution.CodeSizeInvalid, "manifest exceeds the 4 MiB limit"))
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

	img, err := d.reg.CheckManifest(r.Context(), &crdriver.ManifestPush{
		Repository: rt.name, Tag: tag, Digest: digest, ContentType: r.Header.Get(headerContentType), Body: body,
	})
	if err != nil {
		writeManifestErr(w, err)
		return
	}

	_, err = d.reg.PutImage(r.Context(), img)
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

// writeManifestErr writes why a manifest was refused, naming the digest of
// content the repository doesn't hold.
func writeManifestErr(w http.ResponseWriter, err error) {
	if missing, ok := cerrors.DetailOf[crdriver.MissingReference](err); ok {
		distribution.WriteErrorDetail(w, registryErrors().Reasons[crdriver.ECRReasonManifestBlobUnknown],
			cerrors.Message(err), digestDetail{Digest: missing.Digest})

		return
	}

	writeBackendErr(w, err)
}

// writePutErr maps a PutImage failure. Moving a tag on an IMMUTABLE
// repository is TAG_INVALID with the message real ECR returns.
func writePutErr(w http.ResponseWriter, err error, repo, tag string) {
	if cerrors.IsFailedPrecondition(err) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, distribution.CodeTagInvalid,
			"The image tag '"+tag+"' already exists in the '"+repo+
				"' repository and cannot be overwritten because the repository is immutable."))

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
			writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, distribution.CodeDigestInvalid,
				"manifest digest "+digest+" does not match the reference "+reference))

			return "", false
		}

		return "", true
	}

	if !tagPattern.MatchString(reference) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, distribution.CodeTagInvalid, "invalid tag "+strconv.Quote(reference)))
		return "", false
	}

	return reference, true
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
			writeBackendErr(w, wire.WithReason(err, distribution.CodeManifestUnknown))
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
