package ecr

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

func TestCheckManifest(t *testing.T) {
	const ociManifest = "application/vnd.oci.image.manifest.v1+json"

	m, _ := newTestMock()
	ctx := context.Background()
	createTestRepo(t, m, "app")

	config := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("hello")))
	absent := "sha256:" + strings.Repeat("0", 64)

	_, err := m.PutBlob(ctx, "app", config, []byte("hello"))
	require.NoError(t, err)

	image := func(schema int, layers string) string {
		return fmt.Sprintf(`{"schemaVersion":%d,"config":{"digest":%q,"size":5},"layers":[%s]}`, schema, config, layers)
	}
	check := func(repository, contentType, body string) (*driver.ImageManifest, error) {
		return m.CheckManifest(ctx, &driver.ManifestPush{Repository: repository, Tag: "v1", ContentType: contentType, Body: []byte(body)})
	}

	img, err := check("app", ociManifest, image(2, fmt.Sprintf(`{"digest":%q,"size":7},{"digest":%q,"size":1,"urls":["u"]}`, config, absent)))
	require.NoError(t, err)
	assert.Equal(t, ociManifest, img.MediaType)
	assert.EqualValues(t, 8, img.SizeBytes)
	assert.Len(t, img.Layers, 2)

	img, err = check("app", "application/json", image(2, ""))
	require.NoError(t, err)
	assert.Equal(t, mediaTypeDockerManifest, img.MediaType)

	for name, tc := range map[string]struct{ repository, contentType, body, message, missing string }{
		"no JSON":         {"app", "", "{", "manifest is not valid JSON: unexpected end of JSON input", ""},
		"schema 1":        {"app", "", image(1, ""), "unsupported manifest schemaVersion 1", ""},
		"two media types": {"app", "a/b", `{"schemaVersion":2,"mediaType":"c/d"}`, "manifest mediaType c/d does not match Content-Type a/b", ""},
		"no config":       {"ghost", "", `{"schemaVersion":2}`, "image manifest has no config descriptor", ""},
		"missing layer": {
			"app", "", image(2, fmt.Sprintf(`{"digest":%q}`, absent)), "blob " + absent + " is not in the repository", absent,
		},
		"index by tag": {
			"ghost", mediaTypeOCIIndex, `{"schemaVersion":2,"manifests":[{"digest":"v1"}]}`, `index entry digest "v1" is not a sha256 digest`, "",
		},
		"missing child": {
			"app", mediaTypeOCIIndex, fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"digest":%q}]}`, absent),
			"manifest " + absent + " is not in the repository", absent,
		},
		"no repository": {"ghost", "", image(2, ""), `repository "ghost" not found`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := check(tc.repository, tc.contentType, tc.body)
			require.Error(t, err)
			assert.Equal(t, tc.message, cerrors.Message(err))

			missing, _ := cerrors.DetailOf[driver.MissingReference](err)
			assert.Equal(t, tc.missing, missing.Digest)
		})
	}
}
