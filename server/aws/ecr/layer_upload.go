package ecr

import (
	"context"
	"encoding/base64"
	stderrors "errors"
	"net/http"
	"regexp"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// The legacy JSON layer-upload operations (InitiateLayerUpload,
// UploadLayerPart, CompleteLayerUpload, BatchCheckLayerAvailability) are what
// the ECR API exposes for pushing layers without the registry v2 protocol. They
// share storage with the v2 data plane: a layer completed here is pullable with
// docker and a layer pushed with docker is AVAILABLE here.

const (
	// layerPartSize is the part size InitiateLayerUpload advises, 10 MiB.
	layerPartSize = 10 * 1024 * 1024
	// maxLayerPartBytes is the UploadLayerPart blob limit, 20 MiB.
	maxLayerPartBytes = 20 * 1024 * 1024
	maxLayerDigests   = 100
	defaultLayerMedia = "application/vnd.docker.image.rootfs.diff.tar.gzip"
)

var layerDigestPattern = regexp.MustCompile(`^[a-zA-Z0-9\-_+.]+:[a-fA-F0-9]+$`)

// layerBackend is the provider surface the legacy layer operations use.
type layerBackend interface {
	StartLayerUpload(ctx context.Context, repository string) (string, error)
	UploadLayerPart(ctx context.Context, repository, uploadID string, start int64, data []byte) (int64, error)
	LayerUploadStatus(ctx context.Context, repository, uploadID string) (int64, error)
	CompleteLayerUpload(ctx context.Context, repository, uploadID, digest string, data []byte) (int64, error)
	StatBlob(ctx context.Context, repository, digest string) (int64, error)
	MissingBlobs(ctx context.Context, repository string, digests []string) ([]string, error)
}

func (h *Handler) routeLayers(w http.ResponseWriter, r *http.Request, op string) bool {
	switch op {
	case "InitiateLayerUpload":
		h.initiateLayerUpload(w, r)
	case "UploadLayerPart":
		h.uploadLayerPart(w, r)
	case "CompleteLayerUpload":
		h.completeLayerUpload(w, r)
	case "BatchCheckLayerAvailability":
		h.batchCheckLayerAvailability(w, r)
	default:
		return false
	}

	return true
}

func (h *Handler) initiateLayerUpload(w http.ResponseWriter, r *http.Request) {
	be, ok := assertMgr[layerBackend](h, w, "layer upload not supported")
	if !ok {
		return
	}

	var req struct {
		RepositoryName string `json:"repositoryName"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	id, err := be.StartLayerUpload(r.Context(), req.RepositoryName)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{keyUploadID: id, "partSize": layerPartSize})
}

func (h *Handler) uploadLayerPart(w http.ResponseWriter, r *http.Request) {
	be, ok := assertMgr[layerBackend](h, w, "layer upload not supported")
	if !ok {
		return
	}

	var req struct {
		RepositoryName string `json:"repositoryName"`
		UploadID       string `json:"uploadId"`
		PartFirstByte  int64  `json:"partFirstByte"`
		PartLastByte   int64  `json:"partLastByte"`
		LayerPartBlob  string `json:"layerPartBlob"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	data, err := base64.StdEncoding.DecodeString(req.LayerPartBlob)
	if err != nil || int64(len(data)) > maxLayerPartBytes ||
		req.PartFirstByte < 0 || req.PartLastByte < req.PartFirstByte {
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidParameterException",
			"layerPartBlob must be base64 of at most 20 MiB and partFirstByte/partLastByte a valid range")

		return
	}

	if int64(len(data)) != req.PartLastByte-req.PartFirstByte+1 {
		h.writeLayerPartErr(w, r, be, &req.RepositoryName, &req.UploadID, errLayerPartSize)
		return
	}

	end, err := be.UploadLayerPart(r.Context(), req.RepositoryName, req.UploadID, req.PartFirstByte, data)
	if err != nil {
		h.writeLayerPartErr(w, r, be, &req.RepositoryName, &req.UploadID, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		keyRegistryID: h.accountID(r), keyRepositoryName: req.RepositoryName,
		keyUploadID: req.UploadID, "lastByteReceived": end - 1,
	})
}

// writeLayerPartErr answers a rejected part. An InvalidLayerPartException
// carries lastValidByteReceived so the client can resume from there.
func (h *Handler) writeLayerPartErr(
	w http.ResponseWriter, r *http.Request, be layerBackend, repo, uploadID *string, err error,
) {
	if !isException(err, excInvalidLayerPart) && !stderrors.Is(err, errLayerPartSize) {
		writeErr(w, err)
		return
	}

	extra := map[string]any{keyRegistryID: h.accountID(r), keyRepositoryName: *repo, keyUploadID: *uploadID}

	if n, serr := be.LayerUploadStatus(r.Context(), *repo, *uploadID); serr == nil {
		extra["lastValidByteReceived"] = n - 1
	}

	awsjson.WriteErrorFields(w, http.StatusBadRequest, excInvalidLayerPart, err.Error(), extra)
}

func (h *Handler) completeLayerUpload(w http.ResponseWriter, r *http.Request) {
	be, ok := assertMgr[layerBackend](h, w, "layer upload not supported")
	if !ok {
		return
	}

	var req struct {
		RepositoryName string   `json:"repositoryName"`
		UploadID       string   `json:"uploadId"`
		LayerDigests   []string `json:"layerDigests"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if len(req.LayerDigests) == 0 || len(req.LayerDigests) > maxLayerDigests {
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidParameterException", "layerDigests must contain between 1 and 100 digests")
		return
	}

	size, err := be.LayerUploadStatus(r.Context(), req.RepositoryName, req.UploadID)
	if err != nil {
		writeErr(w, err)
		return
	}

	if size == 0 {
		awsjson.WriteError(w, http.StatusBadRequest, "EmptyUploadException",
			"The layer upload is empty: no layer parts were uploaded for upload "+req.UploadID)

		return
	}

	digest := req.LayerDigests[0]
	if _, serr := be.StatBlob(r.Context(), req.RepositoryName, digest); serr == nil {
		awsjson.WriteError(w, http.StatusBadRequest, "LayerAlreadyExistsException",
			"The image layer already exists in the repository "+req.RepositoryName)

		return
	}

	if _, err = be.CompleteLayerUpload(r.Context(), req.RepositoryName, req.UploadID, digest, nil); err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		keyRegistryID: h.accountID(r), keyRepositoryName: req.RepositoryName,
		keyUploadID: req.UploadID, keyLayerDigest: digest,
	})
}

func (h *Handler) batchCheckLayerAvailability(w http.ResponseWriter, r *http.Request) {
	be, ok := assertMgr[layerBackend](h, w, "layer upload not supported")
	if !ok {
		return
	}

	var req struct {
		RepositoryName string   `json:"repositoryName"`
		LayerDigests   []string `json:"layerDigests"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if len(req.LayerDigests) == 0 || len(req.LayerDigests) > maxLayerDigests {
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidParameterException", "layerDigests must contain between 1 and 100 digests")
		return
	}

	missing, err := be.MissingBlobs(r.Context(), req.RepositoryName, req.LayerDigests)
	if err != nil {
		writeErr(w, err)
		return
	}

	gone := make(map[string]bool, len(missing))
	for _, d := range missing {
		gone[d] = true
	}

	layers := []map[string]any{}
	failures := []map[string]any{}

	for _, d := range req.LayerDigests {
		if fail := layerDigestFailure(d); fail != nil {
			failures = append(failures, fail)
			continue
		}

		if gone[d] {
			layers = append(layers, map[string]any{keyLayerDigest: d, keyLayerAvailability: "UNAVAILABLE"})
			continue
		}

		size, _ := be.StatBlob(r.Context(), req.RepositoryName, d)
		layers = append(layers, map[string]any{
			keyLayerDigest: d, keyLayerAvailability: "AVAILABLE", "layerSize": size, "mediaType": defaultLayerMedia,
		})
	}

	wire.WriteJSON(w, map[string]any{"layers": layers, keyFailures: failures})
}

// layerDigestFailure returns the LayerFailure for a malformed digest, or nil.
func layerDigestFailure(d string) map[string]any {
	switch {
	case d == "":
		return map[string]any{keyLayerDigest: d, keyFailureCode: "MissingLayerDigest", keyFailureReason: "The layer digest is missing."}
	case !layerDigestPattern.MatchString(d):
		return map[string]any{keyLayerDigest: d, keyFailureCode: "InvalidLayerDigest", keyFailureReason: "The layer digest is not valid."}
	default:
		return nil
	}
}

// accountID returns the registry id, or "" when the backend cannot tell.
func (h *Handler) accountID(r *http.Request) string {
	if m, ok := any(h.registry).(replicationManager); ok {
		if id, _, err := m.DescribeRegistry(r.Context()); err == nil {
			return id
		}
	}

	return ""
}

var errLayerPartSize = stderrors.New("the layer part size does not match partFirstByte and partLastByte")
