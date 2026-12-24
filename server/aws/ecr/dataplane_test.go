package ecr_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

const (
	ociManifestType = "application/vnd.oci.image.manifest.v1+json"
	ociIndexType    = "application/vnd.oci.image.index.v1+json"
	ociConfigType   = "application/vnd.oci.image.config.v1+json"
	ociLayerType    = "application/vnd.oci.image.layer.v1.tar+gzip"
)

// registryNow pins the emulator clock so push times are deterministic.
var registryNow = time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC) //nolint:gochecknoglobals // test fixture.

// registry is a test registry: the raw v2 endpoint and an SDK client for the
// JSON control plane on the same server.
type registry struct {
	url    string
	client *awsecr.Client
}

func newRegistry(t *testing.T) *registry {
	t.Helper()

	cloud := cloudemu.NewAWS(config.WithClock(config.NewFakeClock(registryNow)))
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{ECR: cloud.ECR}))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	client := awsecr.NewFromConfig(cfg, func(o *awsecr.Options) { o.BaseEndpoint = aws.String(ts.URL) })

	return &registry{url: ts.URL, client: client}
}

func (r *registry) createRepo(t *testing.T, name string, mutability ecrtypes.ImageTagMutability) {
	t.Helper()

	in := &awsecr.CreateRepositoryInput{RepositoryName: aws.String(name)}
	if mutability != "" {
		in.ImageTagMutability = mutability
	}

	if _, err := r.client.CreateRepository(context.Background(), in); err != nil {
		t.Fatalf("CreateRepository(%s): %v", name, err)
	}
}

// reply is a buffered registry response.
type reply struct {
	status int
	header http.Header
	body   []byte
}

// do sends one registry request. A Location header in the reply is relative,
// as the registry returns it, so callers pass paths, not URLs.
func (r *registry) do(t *testing.T, method, path string, body []byte, header map[string]string) reply {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, r.url+path, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	for k, v := range header {
		req.Header.Set(k, v)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	return reply{status: resp.StatusCode, header: resp.Header, body: data}
}

func digestOf(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }

// wantStatus fails unless rep has status want.
func wantStatus(t *testing.T, what string, rep reply, want int) {
	t.Helper()

	if rep.status != want {
		t.Fatalf("%s: status %d, want %d; body %s", what, rep.status, want, rep.body)
	}
}

// wantOCIError fails unless rep is an OCI error envelope with status and code.
func wantOCIError(t *testing.T, what string, rep reply, status int, code string) {
	t.Helper()

	wantStatus(t, what, rep, status)

	var env struct {
		Errors []struct{ Code, Message string } `json:"errors"`
	}
	if err := json.Unmarshal(rep.body, &env); err != nil || len(env.Errors) == 0 {
		t.Fatalf("%s: body %q is not an OCI error envelope (%v)", what, rep.body, err)
	}

	if env.Errors[0].Code != code {
		t.Fatalf("%s: code %q, want %q", what, env.Errors[0].Code, code)
	}
}

// pushChunked uploads data in two PATCH chunks with Content-Range, then
// completes the upload, the way docker does.
func (r *registry) pushChunked(t *testing.T, repo string, data []byte) string {
	t.Helper()

	start := r.do(t, http.MethodPost, "/v2/"+repo+"/blobs/uploads/", nil, nil)
	wantStatus(t, "start upload", start, http.StatusAccepted)

	if got := start.header.Get("Range"); got != "0-0" {
		t.Fatalf("start Range = %q, want 0-0", got)
	}

	if start.header.Get("Docker-Upload-UUID") == "" {
		t.Fatal("start: no Docker-Upload-UUID")
	}

	loc := start.header.Get("Location")
	half := len(data) / 2

	p1 := r.do(t, http.MethodPatch, loc, data[:half], map[string]string{"Content-Range": fmt.Sprintf("0-%d", half-1)})
	wantStatus(t, "patch 1", p1, http.StatusAccepted)

	if got, want := p1.header.Get("Range"), fmt.Sprintf("0-%d", half-1); got != want {
		t.Fatalf("patch 1 Range = %q, want %q", got, want)
	}

	p2 := r.do(t, http.MethodPatch, p1.header.Get("Location"), data[half:], nil)
	wantStatus(t, "patch 2", p2, http.StatusAccepted)

	status := r.do(t, http.MethodGet, loc, nil, nil)
	wantStatus(t, "upload status", status, http.StatusNoContent)

	if got, want := status.header.Get("Range"), fmt.Sprintf("0-%d", len(data)-1); got != want {
		t.Fatalf("status Range = %q, want %q", got, want)
	}

	digest := digestOf(data)

	done := r.do(t, http.MethodPut, p2.header.Get("Location")+"?digest="+digest, nil, nil)
	wantStatus(t, "complete upload", done, http.StatusCreated)

	if got := done.header.Get("Docker-Content-Digest"); got != digest {
		t.Fatalf("complete digest = %q, want %q", got, digest)
	}

	if got, want := done.header.Get("Location"), "/v2/"+repo+"/blobs/"+digest; got != want {
		t.Fatalf("complete Location = %q, want %q", got, want)
	}

	return digest
}

// pushMonolithic uploads data with a single POST ?digest=.
func (r *registry) pushMonolithic(t *testing.T, repo string, data []byte) string {
	t.Helper()

	digest := digestOf(data)
	rep := r.do(t, http.MethodPost, "/v2/"+repo+"/blobs/uploads/?digest="+digest, data, nil)
	wantStatus(t, "monolithic upload", rep, http.StatusCreated)

	return digest
}

func imageManifest(configDigest string, configSize int, layers map[string]int) []byte {
	type desc struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int    `json:"size"`
	}

	doc := struct {
		SchemaVersion int    `json:"schemaVersion"`
		MediaType     string `json:"mediaType"`
		Config        desc   `json:"config"`
		Layers        []desc `json:"layers"`
	}{SchemaVersion: 2, MediaType: ociManifestType, Config: desc{ociConfigType, configDigest, configSize}}

	for d, n := range layers {
		doc.Layers = append(doc.Layers, desc{ociLayerType, d, n})
	}

	out, _ := json.Marshal(doc)

	return out
}

func putManifest(t *testing.T, r *registry, repo, ref string, body []byte, mediaType string) reply {
	t.Helper()

	return r.do(t, http.MethodPut, "/v2/"+repo+"/manifests/"+ref, body, map[string]string{"Content-Type": mediaType})
}

// TestRegistryV2PushPull drives a full docker-style push and pull: chunked
// and monolithic blob uploads, a manifest PUT by tag, then manifest and blob
// GET/HEAD, tags/list, and the JSON control plane's view of the pushed image.
func TestRegistryV2PushPull(t *testing.T) {
	r := newRegistry(t)
	r.createRepo(t, "team/app", "")

	base := r.do(t, http.MethodGet, "/v2/", nil, nil)
	wantStatus(t, "GET /v2/", base, http.StatusOK)

	if got := base.header.Get("Docker-Distribution-API-Version"); got != "registry/2.0" {
		t.Fatalf("API version header = %q", got)
	}

	layer := bytes.Repeat([]byte("layer-bytes-"), 1000)
	config := []byte(`{"architecture":"amd64","os":"linux"}`)

	layerDigest := r.pushChunked(t, "team/app", layer)
	configDigest := r.pushMonolithic(t, "team/app", config)

	manifest := imageManifest(configDigest, len(config), map[string]int{layerDigest: len(layer)})
	manifestDigest := digestOf(manifest)

	put := putManifest(t, r, "team/app", "v1", manifest, ociManifestType)
	wantStatus(t, "PUT manifest", put, http.StatusCreated)

	if got := put.header.Get("Docker-Content-Digest"); got != manifestDigest {
		t.Fatalf("PUT digest = %q, want %q", got, manifestDigest)
	}

	for _, ref := range []string{"v1", manifestDigest} {
		get := r.do(t, http.MethodGet, "/v2/team/app/manifests/"+ref, nil, map[string]string{"Accept": ociManifestType})
		wantStatus(t, "GET manifest "+ref, get, http.StatusOK)

		if !bytes.Equal(get.body, manifest) {
			t.Fatalf("GET manifest %s body differs", ref)
		}

		if get.header.Get("Content-Type") != ociManifestType || get.header.Get("Docker-Content-Digest") != manifestDigest {
			t.Fatalf("GET manifest %s headers = %v", ref, get.header)
		}
	}

	head := r.do(t, http.MethodHead, "/v2/team/app/manifests/v1", nil, nil)
	wantStatus(t, "HEAD manifest", head, http.StatusOK)

	if head.header.Get("Content-Length") != fmt.Sprint(len(manifest)) || len(head.body) != 0 {
		t.Fatalf("HEAD manifest: Content-Length %q, body %d bytes", head.header.Get("Content-Length"), len(head.body))
	}

	blob := r.do(t, http.MethodGet, "/v2/team/app/blobs/"+layerDigest, nil, nil)
	wantStatus(t, "GET blob", blob, http.StatusOK)

	if !bytes.Equal(blob.body, layer) || blob.header.Get("Docker-Content-Digest") != layerDigest {
		t.Fatal("GET blob returned different bytes or digest")
	}

	part := r.do(t, http.MethodGet, "/v2/team/app/blobs/"+layerDigest, nil, map[string]string{"Range": "bytes=12-23"})
	wantStatus(t, "GET blob range", part, http.StatusPartialContent)

	if string(part.body) != "layer-bytes-" {
		t.Fatalf("ranged GET = %q", part.body)
	}

	headBlob := r.do(t, http.MethodHead, "/v2/team/app/blobs/"+configDigest, nil, nil)
	wantStatus(t, "HEAD blob", headBlob, http.StatusOK)

	if headBlob.header.Get("Content-Length") != fmt.Sprint(len(config)) {
		t.Fatalf("HEAD blob Content-Length = %q", headBlob.header.Get("Content-Length"))
	}

	tags := r.do(t, http.MethodGet, "/v2/team/app/tags/list", nil, nil)
	wantStatus(t, "tags/list", tags, http.StatusOK)

	if string(bytes.TrimSpace(tags.body)) != `{"name":"team/app","tags":["v1"]}` {
		t.Fatalf("tags/list = %s", tags.body)
	}

	assertDescribed(t, r, manifestDigest, int64(len(layer)))
}

// assertDescribed checks the JSON control plane sees the image pushed over v2.
func assertDescribed(t *testing.T, r *registry, digest string, size int64) {
	t.Helper()

	out, err := r.client.BatchGetImage(context.Background(), &awsecr.BatchGetImageInput{
		RepositoryName: aws.String("team/app"),
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageTag: aws.String("v1")}},
	})
	if err != nil || len(out.Images) != 1 {
		t.Fatalf("BatchGetImage: %v, %d images", err, len(out.Images))
	}

	if got := aws.ToString(out.Images[0].ImageId.ImageDigest); got != digest {
		t.Fatalf("BatchGetImage digest = %q, want %q", got, digest)
	}

	desc, err := r.client.DescribeImages(context.Background(), &awsecr.DescribeImagesInput{
		RepositoryName: aws.String("team/app"),
	})
	if err != nil || len(desc.ImageDetails) != 1 {
		t.Fatalf("DescribeImages: %v, %+v", err, desc)
	}

	if got := aws.ToInt64(desc.ImageDetails[0].ImageSizeInBytes); got != size {
		t.Fatalf("imageSizeInBytes = %d, want %d", got, size)
	}
}

// TestRegistryV2ManifestAcceptNegotiation checks GET and HEAD honour Accept.
func TestRegistryV2ManifestAcceptNegotiation(t *testing.T) {
	r := newRegistry(t)
	r.createRepo(t, "team/app", "")

	layer := []byte("layer")
	config := []byte(`{"architecture":"amd64","os":"linux"}`)
	layerDigest := r.pushMonolithic(t, "team/app", layer)
	configDigest := r.pushMonolithic(t, "team/app", config)
	manifest := imageManifest(configDigest, len(config), map[string]int{layerDigest: len(layer)})

	put := putManifest(t, r, "team/app", "v1", manifest, ociManifestType)
	wantStatus(t, "PUT manifest", put, http.StatusCreated)

	accepted := []string{
		"",
		ociManifestType,
		ociManifestType + ";q=0.9",
		"application/*",
		"*/*",
		"application/vnd.docker.distribution.manifest.v2+json, " + ociManifestType,
	}

	for _, accept := range accepted {
		get := r.do(t, http.MethodGet, "/v2/team/app/manifests/v1", nil, map[string]string{"Accept": accept})
		wantStatus(t, "GET Accept "+strconv.Quote(accept), get, http.StatusOK)

		if get.header.Get("Content-Type") != ociManifestType || !bytes.Equal(get.body, manifest) {
			t.Fatalf("GET Accept %q: Content-Type %q, body %s", accept, get.header.Get("Content-Type"), get.body)
		}
	}

	rejected := []string{
		"application/vnd.docker.distribution.manifest.v2+json",
		"application/vnd.docker.distribution.manifest.v1+prettyjws",
		"application/vnd.docker.distribution.manifest.v1+json, application/vnd.docker.distribution.manifest.v1+prettyjws",
		ociManifestType + ";q=0",
		"text/html",
	}

	digest := put.header.Get("Docker-Content-Digest")
	for _, accept := range rejected {
		get := r.do(t, http.MethodGet, "/v2/team/app/manifests/"+digest, nil, map[string]string{"Accept": accept})
		wantOCIError(t, "digest GET Accept "+strconv.Quote(accept), get, http.StatusNotFound, "MANIFEST_UNKNOWN")

		tag := r.do(t, http.MethodGet, "/v2/team/app/manifests/v1", nil, map[string]string{"Accept": accept})
		wantStatus(t, "tag GET Accept "+strconv.Quote(accept), tag, http.StatusOK)
	}

	head := r.do(t, http.MethodHead, "/v2/team/app/manifests/"+digest, nil,
		map[string]string{"Accept": "application/vnd.docker.distribution.manifest.v2+json"})
	wantStatus(t, "HEAD unacceptable Accept", head, http.StatusNotFound)
}

// TestRegistryV2DeleteManifest deletes an image by digest over v2.
func TestRegistryV2DeleteManifest(t *testing.T) {
	r := newRegistry(t)
	r.createRepo(t, "app", "")

	config := []byte(`{}`)
	cfg := r.pushMonolithic(t, "app", config)
	manifest := imageManifest(cfg, len(config), nil)
	wantStatus(t, "PUT", putManifest(t, r, "app", "latest", manifest, ociManifestType), http.StatusCreated)

	del := r.do(t, http.MethodDelete, "/v2/app/manifests/"+digestOf(manifest), nil, nil)
	wantStatus(t, "DELETE manifest", del, http.StatusAccepted)

	wantOCIError(t, "GET deleted", r.do(t, http.MethodGet, "/v2/app/manifests/latest", nil, nil),
		http.StatusNotFound, "MANIFEST_UNKNOWN")
	wantOCIError(t, "DELETE again", r.do(t, http.MethodDelete, "/v2/app/manifests/"+digestOf(manifest), nil, nil),
		http.StatusNotFound, "MANIFEST_UNKNOWN")
}

// TestRegistryV2Errors covers the OCI error codes clients branch on.
func TestRegistryV2Errors(t *testing.T) {
	r := newRegistry(t)
	r.createRepo(t, "app", "")
	r.createRepo(t, "other", "")

	missing := digestOf([]byte("never uploaded"))

	cases := []struct {
		name   string
		method string
		path   string
		body   []byte
		header map[string]string
		status int
		code   string
	}{
		{"unknown repo manifest", http.MethodGet, "/v2/nope/manifests/latest", nil, nil, http.StatusNotFound, "NAME_UNKNOWN"},
		{"unknown repo tags", http.MethodGet, "/v2/nope/tags/list", nil, nil, http.StatusNotFound, "NAME_UNKNOWN"},
		{"unknown repo upload", http.MethodPost, "/v2/nope/blobs/uploads/", nil, nil, http.StatusNotFound, "NAME_UNKNOWN"},
		{"unknown manifest", http.MethodGet, "/v2/app/manifests/latest", nil, nil, http.StatusNotFound, "MANIFEST_UNKNOWN"},
		{"unknown blob", http.MethodGet, "/v2/app/blobs/" + missing, nil, nil, http.StatusNotFound, "BLOB_UNKNOWN"},
		{"bad blob digest", http.MethodGet, "/v2/app/blobs/sha256:xyz", nil, nil, http.StatusBadRequest, "DIGEST_INVALID"},
		{"referrers API", http.MethodGet, "/v2/app/referrers/" + missing, nil, nil, http.StatusNotFound, "UNSUPPORTED"},
		{"unknown blob HEAD", http.MethodHead, "/v2/app/blobs/" + missing, nil, nil, http.StatusNotFound, ""},
		{"blob delete", http.MethodDelete, "/v2/app/blobs/" + missing, nil, nil, http.StatusMethodNotAllowed, "UNSUPPORTED"},
		{"unknown upload", http.MethodPatch, "/v2/app/blobs/uploads/abc", []byte("x"), nil, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN"},
		{
			"monolithic digest mismatch", http.MethodPost, "/v2/app/blobs/uploads/?digest=" + missing,
			[]byte("other bytes"), nil, http.StatusBadRequest, "DIGEST_INVALID",
		},
		{"bad pagination", http.MethodGet, "/v2/app/tags/list?n=-1", nil, nil, http.StatusBadRequest, "PAGINATION_NUMBER_INVALID"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep := r.do(t, tc.method, tc.path, tc.body, tc.header)
			if tc.code == "" { // HEAD: no body, the status says it.
				wantStatus(t, tc.name, rep, tc.status)
				return
			}

			wantOCIError(t, tc.name, rep, tc.status, tc.code)
		})
	}
}

// TestRegistryV2UploadSessionErrors covers out-of-order chunks, a digest that
// does not match the uploaded bytes, and a session used under another
// repository.
func TestRegistryV2UploadSessionErrors(t *testing.T) {
	r := newRegistry(t)
	r.createRepo(t, "app", "")
	r.createRepo(t, "other", "")

	loc := r.do(t, http.MethodPost, "/v2/app/blobs/uploads/", nil, nil).header.Get("Location")

	wantStatus(t, "patch", r.do(t, http.MethodPatch, loc, []byte("abcd"), nil), http.StatusAccepted)

	gap := r.do(t, http.MethodPatch, loc, []byte("ef"), map[string]string{"Content-Range": "10-11"})
	wantOCIError(t, "out-of-order chunk", gap, http.StatusRequestedRangeNotSatisfiable, "BLOB_UPLOAD_INVALID")

	if got := gap.header.Get("Range"); got != "0-3" {
		t.Fatalf("416 Range = %q, want 0-3", got)
	}

	bad := r.do(t, http.MethodPatch, loc, []byte("ef"), map[string]string{"Content-Range": "4-9"})
	wantOCIError(t, "range longer than body", bad, http.StatusRequestedRangeNotSatisfiable, "BLOB_UPLOAD_INVALID")

	foreign := strings.Replace(loc, "/v2/app/", "/v2/other/", 1)
	wantOCIError(t, "session under other repo", r.do(t, http.MethodGet, foreign, nil, nil),
		http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN")

	wantOCIError(t, "complete without digest", r.do(t, http.MethodPut, loc, nil, nil),
		http.StatusBadRequest, "DIGEST_INVALID")

	wrong := digestOf([]byte("abcdX"))
	wantOCIError(t, "complete with wrong digest", r.do(t, http.MethodPut, loc+"?digest="+wrong, nil, nil),
		http.StatusBadRequest, "DIGEST_INVALID")

	// The session ends once its digest is checked; the client starts over.
	wantOCIError(t, "session gone after mismatch", r.do(t, http.MethodGet, loc, nil, nil),
		http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN")

	loc2 := r.do(t, http.MethodPost, "/v2/app/blobs/uploads/", nil, nil).header.Get("Location")
	wantStatus(t, "cancel", r.do(t, http.MethodDelete, loc2, nil, nil), http.StatusNoContent)
	wantOCIError(t, "cancelled", r.do(t, http.MethodGet, loc2, nil, nil), http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN")
}

// TestRegistryV2ManifestValidation covers manifest PUTs a real registry
// refuses, and the idempotent re-push of a tag.
func TestRegistryV2ManifestValidation(t *testing.T) {
	r := newRegistry(t)
	r.createRepo(t, "app", "")
	r.createRepo(t, "locked", ecrtypes.ImageTagMutabilityImmutable)

	config := []byte(`{"os":"linux"}`)
	cfg := r.pushMonolithic(t, "app", config)
	missing := digestOf([]byte("layer never uploaded"))

	noLayer := imageManifest(cfg, len(config), map[string]int{missing: 3})
	wantOCIError(t, "missing layer", putManifest(t, r, "app", "v1", noLayer, ociManifestType),
		http.StatusBadRequest, "MANIFEST_BLOB_UNKNOWN")

	ok := imageManifest(cfg, len(config), nil)
	wantOCIError(t, "digest reference mismatch", putManifest(t, r, "app", missing, ok, ociManifestType),
		http.StatusBadRequest, "DIGEST_INVALID")
	wantOCIError(t, "invalid tag", putManifest(t, r, "app", ".bad", ok, ociManifestType),
		http.StatusBadRequest, "TAG_INVALID")
	wantOCIError(t, "not json", putManifest(t, r, "app", "v1", []byte("{"), ociManifestType),
		http.StatusBadRequest, "MANIFEST_INVALID")
	wantOCIError(t, "schema 1", putManifest(t, r, "app", "v1", []byte(`{"schemaVersion":1}`), ociManifestType),
		http.StatusBadRequest, "MANIFEST_INVALID")
	wantOCIError(t, "image manifest without config",
		putManifest(t, r, "app", "v1", []byte(`{"schemaVersion":2,"mediaType":"`+ociManifestType+`","layers":[]}`), ociManifestType),
		http.StatusBadRequest, "MANIFEST_INVALID")
	wantOCIError(t, "too large", putManifest(t, r, "app", "v1", bytes.Repeat([]byte(" "), 4<<20+1), ociManifestType),
		http.StatusRequestEntityTooLarge, "SIZE_INVALID")
	wantOCIError(t, "media type mismatch", putManifest(t, r, "app", "v1", ok, "application/vnd.docker.distribution.manifest.v2+json"),
		http.StatusBadRequest, "MANIFEST_INVALID")

	wantStatus(t, "push by digest", putManifest(t, r, "app", digestOf(ok), ok, ociManifestType), http.StatusCreated)
	wantStatus(t, "push tag", putManifest(t, r, "app", "v1", ok, ociManifestType), http.StatusCreated)
	wantStatus(t, "re-push same tag", putManifest(t, r, "app", "v1", ok, ociManifestType), http.StatusCreated)

	// IMMUTABLE: the tag cannot move to another manifest.
	lcfg := r.pushMonolithic(t, "locked", config)
	first := imageManifest(lcfg, len(config), nil)
	wantStatus(t, "locked v1", putManifest(t, r, "locked", "v1", first, ociManifestType), http.StatusCreated)

	other := []byte(`{"schemaVersion":2,"mediaType":"` + ociManifestType + `","config":{"mediaType":"` +
		ociConfigType + `","digest":"` + lcfg + `","size":14},"layers":[],"annotations":{"x":"y"}}`)
	moved := putManifest(t, r, "locked", "v1", other, ociManifestType)
	wantOCIError(t, "move immutable tag", moved, http.StatusBadRequest, "TAG_INVALID")

	if !strings.Contains(string(moved.body), "cannot be overwritten because the repository is immutable") {
		t.Fatalf("immutable message = %s", moved.body)
	}
}

// TestRegistryV2IndexAndMount pushes an image index whose child must already
// be in the repository, and mounts a blob from another repository.
func TestRegistryV2IndexAndMount(t *testing.T) {
	r := newRegistry(t)
	r.createRepo(t, "src", "")
	r.createRepo(t, "dst", "")

	config := []byte(`{"os":"linux"}`)
	cfg := r.pushMonolithic(t, "src", config)

	// Real ECR ignores the mount parameters until BLOB_MOUNTING is ENABLED.
	off := r.do(t, http.MethodPost, "/v2/dst/blobs/uploads/?mount="+cfg+"&from=src", nil, nil)
	wantStatus(t, "mount with blob mounting off opens an upload", off, http.StatusAccepted)

	if _, err := r.client.PutAccountSetting(context.Background(), &awsecr.PutAccountSettingInput{
		Name: aws.String("BLOB_MOUNTING"), Value: aws.String("ENABLED"),
	}); err != nil {
		t.Fatalf("PutAccountSetting: %v", err)
	}

	mount := r.do(t, http.MethodPost, "/v2/dst/blobs/uploads/?mount="+cfg+"&from=src", nil, nil)
	wantStatus(t, "mount", mount, http.StatusCreated)

	if got := mount.header.Get("Location"); got != "/v2/dst/blobs/"+cfg {
		t.Fatalf("mount Location = %q", got)
	}

	fallback := r.do(t, http.MethodPost, "/v2/dst/blobs/uploads/?mount="+digestOf([]byte("x"))+"&from=src", nil, nil)
	wantStatus(t, "mount of unknown blob opens an upload", fallback, http.StatusAccepted)

	child := imageManifest(cfg, len(config), nil)
	childDigest := digestOf(child)
	index := []byte(`{"schemaVersion":2,"mediaType":"` + ociIndexType + `","manifests":[{"mediaType":"` +
		ociManifestType + `","digest":"` + childDigest + `","size":` + fmt.Sprint(len(child)) + `}]}`)

	wantOCIError(t, "index before child", putManifest(t, r, "dst", "multi", index, ociIndexType),
		http.StatusBadRequest, "MANIFEST_BLOB_UNKNOWN")

	// A child named by tag is refused even when the tag exists.
	wantStatus(t, "tagged image", putManifest(t, r, "dst", "latest", child, ociManifestType), http.StatusCreated)

	byTag := []byte(`{"schemaVersion":2,"mediaType":"` + ociIndexType + `","manifests":[{"mediaType":"` +
		ociManifestType + `","digest":"latest","size":` + fmt.Sprint(len(child)) + `}]}`)
	wantOCIError(t, "index child by tag", putManifest(t, r, "dst", "bytag", byTag, ociIndexType),
		http.StatusBadRequest, "MANIFEST_INVALID")

	wantStatus(t, "child", putManifest(t, r, "dst", childDigest, child, ociManifestType), http.StatusCreated)
	wantStatus(t, "index", putManifest(t, r, "dst", "multi", index, ociIndexType), http.StatusCreated)

	get := r.do(t, http.MethodGet, "/v2/dst/manifests/multi", nil, nil)
	if get.header.Get("Content-Type") != ociIndexType || !bytes.Equal(get.body, index) {
		t.Fatalf("GET index: type %q", get.header.Get("Content-Type"))
	}
}

// TestRegistryV2TagsPagination pages tags/list with n and last.
func TestRegistryV2TagsPagination(t *testing.T) {
	r := newRegistry(t)
	r.createRepo(t, "app", "")

	config := []byte(`{}`)
	cfg := r.pushMonolithic(t, "app", config)

	for _, tag := range []string{"c", "a", "b"} {
		m := []byte(`{"schemaVersion":2,"mediaType":"` + ociManifestType + `","config":{"mediaType":"` +
			ociConfigType + `","digest":"` + cfg + `","size":2},"layers":[],"annotations":{"t":"` + tag + `"}}`)
		wantStatus(t, "push "+tag, putManifest(t, r, "app", tag, m, ociManifestType), http.StatusCreated)
	}

	first := r.do(t, http.MethodGet, "/v2/app/tags/list?n=2", nil, nil)
	if string(bytes.TrimSpace(first.body)) != `{"name":"app","tags":["a","b"]}` {
		t.Fatalf("page 1 = %s", first.body)
	}

	if got, want := first.header.Get("Link"), `</v2/app/tags/list?last=b&n=2>; rel="next"`; got != want {
		t.Fatalf("Link = %q, want %q", got, want)
	}

	second := r.do(t, http.MethodGet, "/v2/app/tags/list?n=2&last=b", nil, nil)
	if string(bytes.TrimSpace(second.body)) != `{"name":"app","tags":["c"]}` || second.header.Get("Link") != "" {
		t.Fatalf("page 2 = %s, Link %q", second.body, second.header.Get("Link"))
	}
}

// doNoRedirect sends a single HTTP request without following 3xx redirects.
func (r *registry) doNoRedirect(t *testing.T, method, path string, header map[string]string) reply {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, r.url+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	for k, v := range header {
		req.Header.Set(k, v)
	}

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	return reply{status: resp.StatusCode, header: resp.Header, body: data}
}

// TestRegistryV2BlobGETRedirectsToPresignedS3URL is a regression guard for
// #1713: GET /v2/<name>/blobs/<digest> must answer 307 Temporary Redirect with
// a time-limited, signed S3-style URL under prod-<region>-starport-layer-bucket,
// HEAD must stay 200 OK, and following the Location without Authorization must
// return the blob bytes while unsigned/tampered requests to the S3 path fail.
func TestRegistryV2BlobGETRedirectsToPresignedS3URL(t *testing.T) {
	r := newRegistry(t)
	r.createRepo(t, "team/app", "")

	layer := []byte("redirected-layer-payload-0123456789")
	digest := r.pushMonolithic(t, "team/app", layer)

	head := r.doNoRedirect(t, http.MethodHead, "/v2/team/app/blobs/"+digest, nil)
	wantStatus(t, "HEAD blob", head, http.StatusOK)

	if head.header.Get("Content-Length") != fmt.Sprint(len(layer)) {
		t.Fatalf("HEAD Content-Length = %q, want %d", head.header.Get("Content-Length"), len(layer))
	}

	redir := r.doNoRedirect(t, http.MethodGet, "/v2/team/app/blobs/"+digest, map[string]string{
		"Authorization": "Basic QVdTOmNsb3VkZW11",
	})
	wantStatus(t, "GET blob 307", redir, http.StatusTemporaryRedirect)

	if got := redir.header.Get("Docker-Content-Digest"); got != digest {
		t.Fatalf("307 Docker-Content-Digest = %q, want %q", got, digest)
	}

	loc := redir.header.Get("Location")
	if !strings.Contains(loc, "/prod-us-east-1-starport-layer-bucket/") {
		t.Fatalf("Location = %q, want prod-us-east-1-starport-layer-bucket path", loc)
	}

	for _, param := range []string{"X-Amz-Algorithm=AWS4-HMAC-SHA256", "X-Amz-Credential=", "X-Amz-Date=", "X-Amz-Expires=3600", "X-Amz-Signature="} {
		if !strings.Contains(loc, param) {
			t.Fatalf("Location %q missing %q", loc, param)
		}
	}

	// Simulate docker/crane/oras stripping Authorization on redirect.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, loc, nil)
	if err != nil {
		t.Fatalf("new presigned request: %v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET presigned: %v", err)
	}
	defer resp.Body.Close()

	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(got, layer) {
		t.Fatalf("presigned GET = %d %q, want 200 %q", resp.StatusCode, got, layer)
	}

	// An unsigned read of the starport path without a signature is refused.
	barePath := loc[:strings.IndexByte(loc, '?')]
	unsigned := r.doNoRedirect(t, http.MethodGet, strings.TrimPrefix(barePath, r.url), nil)
	wantStatus(t, "unsigned starport path", unsigned, http.StatusForbidden)

	// Tampered signature and unsupported methods on the starport path fail.
	tampered := r.doNoRedirect(t, http.MethodGet, strings.TrimPrefix(loc, r.url)+"00", nil)
	wantStatus(t, "tampered signature", tampered, http.StatusForbidden)

	putStarport := r.doNoRedirect(t, http.MethodPut, strings.TrimPrefix(loc, r.url), nil)
	wantStatus(t, "PUT starport path", putStarport, http.StatusMethodNotAllowed)
}

// TestRegistryV2BlobDirectOption checks that Drivers.ECRServeBlobsDirectly turns
// the 307 redirect off: the blob comes back with 200 OK.
func TestRegistryV2BlobDirectOption(t *testing.T) {
	cloud := cloudemu.NewAWS(config.WithClock(config.NewFakeClock(registryNow)))
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{ECR: cloud.ECR, ECRServeBlobsDirectly: true}))
	t.Cleanup(ts.Close)

	if _, err := cloud.ECR.CreateRepository(context.Background(), crdriver.RepositoryConfig{Name: "direct"}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	r := &registry{url: ts.URL}
	payload := []byte("direct-blob-bytes")
	digest := r.pushMonolithic(t, "direct", payload)

	direct := r.doNoRedirect(t, http.MethodGet, "/v2/direct/blobs/"+digest, nil)
	wantStatus(t, "direct GET blob", direct, http.StatusOK)

	if direct.header.Get("Location") != "" || !bytes.Equal(direct.body, payload) {
		t.Fatalf("direct GET = loc %q body %q, want empty loc and %q", direct.header.Get("Location"), direct.body, payload)
	}
}

// TestRegistryV2RedirectScheme checks the redirect keeps the scheme the client
// used, also behind a chain of TLS-terminating proxies.
func TestRegistryV2RedirectScheme(t *testing.T) {
	r := newRegistry(t)
	r.createRepo(t, "scheme", "")
	path := "/v2/scheme/blobs/" + r.pushMonolithic(t, "scheme", []byte("scheme-blob"))

	for forwarded, want := range map[string]string{
		"": "http://", "https": "https://", "https, http": "https://", "HTTPS,http": "https://", "http, https": "http://",
	} {
		rep := r.doNoRedirect(t, http.MethodGet, path, map[string]string{"X-Forwarded-Proto": forwarded})
		wantStatus(t, "GET blob", rep, http.StatusTemporaryRedirect)

		if loc := rep.header.Get("Location"); !strings.HasPrefix(loc, want) {
			t.Errorf("X-Forwarded-Proto %q: Location = %q, want %s", forwarded, loc, want)
		}
	}
}
