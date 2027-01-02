package persist_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	artifactdriver "github.com/stackshy/cloudemu/v2/services/codeartifact/driver"
	registrydriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	lambdadriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

const markerSize = 4 << 10

func marker(t *testing.T) []byte {
	t.Helper()

	b := make([]byte, markerSize)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}

	return b
}

// must fails the test for the first error.
func must(t *testing.T, errs ...error) {
	t.Helper()

	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

func digestHex(b []byte) string {
	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:])
}

// assetTargets returns the services of a server's four providers, with data
// stored in every one that keeps object bodies.
func assetTargets(t *testing.T, data []byte) map[string]persist.Services {
	t.Helper()

	return newAssetClouds(t, data).targets(t)
}

// assetClouds are the four providers of one server.
type assetClouds struct {
	aws   *awsprovider.Provider
	azure *azureprovider.Provider
	gcp   *gcpprovider.Provider
	oci   *ociprovider.Provider

	upload string // the token of the Cloud Functions source upload
}

// emptyClouds has a function engine: without one, no provider keeps the code
// of a function.
func emptyClouds() assetClouds {
	var rec enginetest.Recorder

	engine := config.WithFunctionEngine(rec.Function())

	return assetClouds{aws: cloudemu.NewAWS(engine), azure: cloudemu.NewAzure(), gcp: cloudemu.NewGCP(engine), oci: cloudemu.NewOCI()}
}

// functionWithCode is a function whose deployment package is code.
func functionWithCode(code []byte) lambdadriver.FunctionConfig {
	return lambdadriver.FunctionConfig{Name: "assets", Runtime: "python3.12", Handler: "h.h", Code: code}
}

// gcpFunctionWithCode is functionWithCode with a Cloud Functions runtime name.
func gcpFunctionWithCode(code []byte) lambdadriver.FunctionConfig {
	cfg := functionWithCode(code)
	cfg.Runtime = "python312"

	return cfg
}

func (c assetClouds) targets(t *testing.T) map[string]persist.Services {
	t.Helper()

	return map[string]persist.Services{
		"aws": snapServices(t, c.aws), "azure": snapServices(t, c.azure), "gcp": snapServices(t, c.gcp), "oci": snapServices(t, c.oci),
	}
}

func newAssetClouds(t *testing.T, data []byte) assetClouds {
	t.Helper()

	ctx, c := t.Context(), emptyClouds()
	aws, azure, gcp, oci := c.aws, c.azure, c.gcp, c.oci

	must(t, aws.S3.CreateBucket(ctx, "assets"), aws.S3.SetBucketVersioning(ctx, "assets", true),
		aws.S3.PutObject(ctx, "assets", "k", data, "", nil), aws.S3.PutObject(ctx, "assets", "k", data, "", nil))

	_, repoErr := aws.ECR.CreateRepository(ctx, registrydriver.RepositoryConfig{Name: "assets"})
	_, blobErr := aws.ECR.PutBlob(ctx, "assets", "sha256:"+digestHex(data), data)
	_, layerErr := aws.Lambda.PublishLayerVersion(ctx, lambdadriver.LayerConfig{Name: "assets", Content: data})
	_, fnErr := aws.Lambda.CreateFunction(ctx, functionWithCode(data))
	must(t, repoErr, blobErr, layerErr, fnErr)

	_, domainErr := aws.CodeArtifact.CreateDomain(ctx, &artifactdriver.CreateDomainInput{Name: "assets"})
	_, repositoryErr := aws.CodeArtifact.CreateRepository(ctx, &artifactdriver.CreateRepositoryInput{Domain: "assets", Repository: "assets"})
	_, publishErr := aws.CodeArtifact.PublishPackageVersion(ctx, &artifactdriver.PublishInput{
		Ref:     artifactdriver.PackageRef{Domain: "assets", Repository: "assets", Format: "generic", Namespace: "ns", Package: "p"},
		Version: "1", AssetName: "asset", SHA256: digestHex(data), Content: data,
	})
	must(t, domainErr, repositoryErr, publishErr)

	blobs := azure.BlobStorage
	must(t, blobs.CreateBucket(ctx, "assets"), blobs.PutObject(ctx, "assets", "block", data, "", nil))

	_, pageErr := blobs.CreatePageBlob(ctx, "assets", "page", 2*markerSize, nil, nil)
	_, writeErr := blobs.PutPage(ctx, "assets", "page", markerSize, 2*markerSize-1, data)
	_, appendErr := blobs.CreateAppendBlob(ctx, "assets", "append", "", nil)
	_, _, _, addErr := blobs.AppendBlock(ctx, "assets", "append", data)
	_, _, snapErr := blobs.CreateBlobSnapshot(ctx, "assets", "append")
	must(t, pageErr, writeErr, appendErr, addErr, snapErr)

	_, gcpFnErr := gcp.CloudFunctions.CreateFunction(ctx, gcpFunctionWithCode(data))
	upload, uploadErr := gcp.CloudFunctions.GenerateUploadURL(ctx)
	must(t, gcpFnErr, uploadErr, gcp.CloudFunctions.PutUpload(ctx, upload, data))

	c.upload = upload

	must(t, gcp.GCS.CreateBucket(ctx, "assets"), gcp.GCS.PutObject(ctx, "assets", "k", data, "", nil),
		oci.ObjectStorage.CreateBucket(ctx, "assets"), oci.ObjectStorage.PutObject(ctx, "assets", "k", data, "", nil))

	return c
}

// holdsBytes reports whether text holds data as it is or as base64, at any of
// the three offsets a longer base64 text can put it.
func holdsBytes(text, data []byte) bool {
	if bytes.Contains(text, data) {
		return true
	}

	const group = 3

	for off := range group {
		part := data[off:]
		part = part[:len(part)/group*group]

		if bytes.Contains(text, []byte(base64.StdEncoding.EncodeToString(part))) {
			return true
		}
	}

	return false
}

// TestNoBodiesInsideSegments puts the same random bytes in every service that
// keeps object bodies, a page write and an append included. No service has
// them in its own state: they are in the snapshot's body table.
func TestNoBodiesInsideSegments(t *testing.T) {
	data := marker(t)

	snap, err := persisttest.Capture(t.Context(), assetTargets(t, data), persist.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	for provider, ps := range snap.Providers {
		for key, state := range ps {
			if holdsBytes(state, data) {
				t.Errorf("the state of %s/%s holds object bytes", provider, key)
			}
		}
	}

	if _, ok := snap.Bodies[digestHex(data)]; !ok {
		t.Error("the body table does not hold the bytes")
	}
}

// TestSameBodyIsOneChunk: whole objects with the same bytes are one chunk in
// the snapshot, whatever service or cloud holds them.
func TestSameBodyIsOneChunk(t *testing.T) {
	data := marker(t)

	snap, err := persisttest.Capture(t.Context(), assetTargets(t, data), persist.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	// The other chunk is the page blob, zeros followed by the page.
	if _, ok := snap.Bodies[digestHex(data)]; !ok || len(snap.Bodies) != 2 {
		t.Errorf("%d chunks, the bytes among them %v; want 2 and true", len(snap.Bodies), ok)
	}
}

// TestSameBodyRestoresEverywhere writes a bundle and restores it: every service
// has its bytes again.
func TestSameBodyRestoresEverywhere(t *testing.T) {
	ctx, data := t.Context(), marker(t)
	src := newAssetClouds(t, data)

	snap, err := persisttest.Export(ctx, src.targets(t), persist.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	c := emptyClouds()
	aws, azure, gcp, oci := c.aws, c.azure, c.gcp, c.oci

	must(t, persisttest.Restore(ctx, snap, c.targets(t)))

	zip, zipErr := aws.Lambda.GetLayerVersionContent(ctx, "assets", 1)
	source, sourceErr := gcp.CloudFunctions.TakeUpload(ctx, src.upload)
	must(t, zipErr, sourceErr)

	got := map[string][]byte{"aws/lambda layer": zip, "gcp/cloudfunctions upload": source}

	s3Obj, s3Err := aws.S3.GetObject(ctx, "assets", "k")
	gcsObj, gcsErr := gcp.GCS.GetObject(ctx, "assets", "k")
	ociObj, ociErr := oci.ObjectStorage.GetObject(ctx, "assets", "k")
	block, blockErr := azure.BlobStorage.GetObject(ctx, "assets", "block")
	page, pageErr := azure.BlobStorage.GetObject(ctx, "assets", "page")
	added, addErr := azure.BlobStorage.GetObject(ctx, "assets", "append")
	must(t, s3Err, gcsErr, ociErr, blockErr, pageErr, addErr)

	layer, layerErr := aws.ECR.GetBlob(ctx, "assets", "sha256:"+digestHex(data))
	must(t, layerErr)

	got["aws/s3"], got["gcp/gcs"], got["oci/objectstorage"] = s3Obj.Data, gcsObj.Data, ociObj.Data
	got["azure block"], got["azure append"], got["aws/ecr"] = block.Data, added.Data, layer
	got["azure page"] = page.Data[markerSize:]

	for name, b := range got {
		if !bytes.Equal(b, data) {
			t.Errorf("%s: %d bytes that differ from what was stored", name, len(b))
		}
	}

	if !slices.Equal(page.Data[:markerSize], make([]byte, markerSize)) {
		t.Error("azure page: the page nobody wrote is not zero")
	}
}

// TestSnapshotFrozenWhileWriting encodes a snapshot while clients write to
// the same objects: the bytes are those of the moment it was taken. Run it
// with -race: the encode reads no map that a writer edits.
func TestSnapshotFrozenWhileWriting(t *testing.T) {
	ctx, data := t.Context(), marker(t)
	c := newAssetClouds(t, data)

	_, fnErr := c.aws.Lambda.CreateFunction(ctx, lambdadriver.FunctionConfig{Name: "fn", Runtime: "python3.12", Handler: "h.h"})
	must(t, fnErr)

	write := func(i int) error { return c.write(ctx, i, data) }
	must(t, write(0))

	type taken struct {
		name   string
		frozen snapshot.Frozen
		want   []byte
	}

	var all []taken

	for provider, services := range c.targets(t) {
		for _, key := range []string{"s3", "ecr", "lambda", "codeartifact", "blobstorage", "gcs", "cloudfunctions", "objectstorage"} {
			svc, ok := services[key]
			if !ok {
				continue
			}

			f, err := svc.Snapshot(ctx, snapshot.Options{IncludeBodies: true})
			must(t, err)

			seg, err := snapshot.Encode(ctx, f, snapshot.BodyTable{})
			must(t, err)

			all = append(all, taken{provider + "/" + key, f, seg.State})
		}
	}

	const (
		services = 8
		rounds   = 40
	)

	if len(all) != services {
		t.Fatalf("%d services with bodies, want %d", len(all), services)
	}

	var wg sync.WaitGroup

	wg.Go(func() {
		for i := range rounds {
			if err := write(i + 1); err != nil {
				t.Errorf("write %d: %v", i+1, err)
			}
		}
	})

	for _, s := range all {
		wg.Go(func() {
			for range rounds {
				seg, err := snapshot.Encode(ctx, s.frozen, snapshot.BodyTable{})
				if err != nil || !bytes.Equal(seg.State, s.want) {
					t.Errorf("%s: the snapshot changed after it was taken (%v)", s.name, err)

					return
				}
			}
		})
	}

	wg.Wait()
}

// write changes bytes and settings of the objects newAssetClouds made.
func (c assetClouds) write(ctx context.Context, i int, data []byte) error {
	tag := map[string]string{"round": strconv.Itoa(i)}
	blobs := c.azure.BlobStorage

	_, pageErr := blobs.PutPage(ctx, "assets", "page", 0, markerSize-1, data)
	_, _, _, addErr := blobs.AppendBlock(ctx, "assets", "append", data[:1])
	_, metaErr := blobs.SetBlobMetadata(ctx, "assets", "block", tag)

	_, layerErr := c.aws.Lambda.PublishLayerVersion(ctx, lambdadriver.LayerConfig{Name: "assets", Content: data})
	_, publishErr := c.aws.CodeArtifact.UpdatePackageVersionsStatus(ctx, &artifactdriver.UpdateStatusInput{
		VersionsInput: artifactdriver.VersionsInput{
			Ref:      artifactdriver.PackageRef{Domain: "assets", Repository: "assets", Format: "generic", Namespace: "ns", Package: "p"},
			Versions: []string{"1"},
		},
		TargetStatus: []string{artifactdriver.VersionStatusUnlisted, artifactdriver.VersionStatusPublished}[i%2],
	})

	return errors.Join(pageErr, addErr, metaErr, layerErr, publishErr,
		c.aws.S3.PutObjectTagging(ctx, "assets", "k", tag), c.aws.S3.PutObject(ctx, "assets", "k", data, "", tag),
		c.aws.ECR.TagRepository(ctx, "assets", tag),
		c.aws.Lambda.AddPermission(ctx, "fn", "", lambdadriver.PermissionStatement{
			StatementID: "s" + strconv.Itoa(i), Action: "lambda:InvokeFunction", Principal: "*",
		}),
		c.gcp.GCS.PutObjectTagging(ctx, "assets", "k", tag), c.gcp.GCS.PutObject(ctx, "assets", "k", data, "", tag),
		c.oci.ObjectStorage.PutObject(ctx, "assets", "k", data, "", tag))
}

// BenchmarkPauseWithNewBodies measures S3's Snapshot, the part of a save that
// writers wait for, with 100 new 1 MiB objects. It copies handles, so it must
// not depend on the size of the bodies.
func BenchmarkPauseWithNewBodies(b *testing.B) {
	const (
		objects = 100
		size    = 1 << 20
	)

	ctx := context.Background()
	data := make([]byte, size)

	for range b.N {
		b.StopTimer()

		aws := cloudemu.NewAWS()
		if err := aws.S3.CreateBucket(ctx, "bench"); err != nil {
			b.Fatal(err)
		}

		for i := range objects {
			data[0] = byte(i)

			if err := aws.S3.PutObject(ctx, "bench", string(rune('a'+i)), data, "", nil); err != nil {
				b.Fatal(err)
			}
		}

		b.StartTimer()

		if _, err := aws.S3.Snapshot(ctx, snapshot.Options{IncludeBodies: true}); err != nil {
			b.Fatal(err)
		}
	}
}
