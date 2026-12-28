//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	btadminpb "cloud.google.com/go/bigtable/admin/apiv2/adminpb"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
)

const (
	volumeBucket = "p07-volume"
	volumeKey    = "kept.txt"
	volumeBody   = "kept across docker rm"
)

// errBodyChanged means an object came back with other bytes than were put.
var errBodyChanged = errors.New("object body changed")

// TestPersistDockerVolumeRestart is row P07: the documented Docker setup, a
// named volume at /data with --persist --state-file /data/state.json, keeps
// state when the container is removed. The image runs as its own user, the
// state is saved on docker stop, docker rm -v removes the container (the named
// volume stays), and a new docker run on the same volume serves the object
// again. Docker mode only.
func TestPersistDockerVolumeRestart(t *testing.T) {
	persistDockerVolumeRestart(t)
}

// persistDockerVolumeRestart runs P07 on the image extra names (the plain
// image when it names none).
func persistDockerVolumeRestart(t *testing.T, extra ...servetest.Option) {
	t.Helper()

	inst := servetest.Start(t, append([]servetest.Option{
		servetest.WithLeg(servetest.LegAWS),
		servetest.WithProviders(servetest.AWS),
		servetest.WithVolume(),
		servetest.WithPersist("scheduled"),
	}, extra...)...)

	ctx := t.Context()
	s3c := awsS3(inst)

	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(volumeBucket)}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if _, err := s3c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(volumeBucket), Key: aws.String(volumeKey), Body: strings.NewReader(volumeBody),
	}); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	inst.Restart(servetest.StopGraceful)

	servetest.Expect(t, nil, "P07", func() error {
		out, err := awsS3(inst).GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(volumeBucket), Key: aws.String(volumeKey)})
		if err != nil {
			return err
		}

		defer out.Body.Close()

		b, err := io.ReadAll(out.Body)
		if err != nil {
			return err
		}

		if string(b) != volumeBody {
			return fmt.Errorf("%w: %q, want %q", errBodyChanged, b, volumeBody)
		}

		return nil
	})
}

// persistRow is one row of the persistence policy tables: run
// starts its own instances with the options on (the row's leg, and the image
// of an engines run) and returns the row's failure.
type persistRow struct {
	label string
	leg   servetest.Leg
	gap   *servetest.Gap
	run   func(t *testing.T, on servetest.Option) error
}

// runPersistRows runs every row; extra options (an image) reach every
// instance a row starts.
func runPersistRows(t *testing.T, rows []persistRow, extra ...servetest.Option) {
	t.Helper()

	servetest.SkipInShort(t, "builds and execs a binary")

	for _, r := range rows {
		t.Run(r.label, func(t *testing.T) {
			on := servetest.Options(append([]servetest.Option{servetest.WithLeg(r.leg)}, extra...)...)
			servetest.Expect(t, r.gap, r.label, func() error { return r.run(t, on) })
		})
	}
}

// schema5State is a state file the last schema 5 build (3bbdfec2) saved with
// an S3 bucket, an Azure resource group, a GCS bucket, an OCI VCN and an EKS
// cluster holding one ConfigMap.
const schema5State = "testdata/state_schema5.json"

var (
	errStartedOnOlderFile = errors.New("exit 0: serve kept running on a state file from an older build")
	errOlderFileExit0     = errors.New("exit 0: serve exited 0 on a state file from an older build")
	errOlderFileMessage   = errors.New("the start error does not name the file and \"older build\"")
	errOlderFileSlow      = errors.New("serve took more than 5s to refuse the state file")
	errOlderFileChanged   = errors.New("the state file changed")
)

// TestServeExitsOnDevelopmentStateFile: a state file an older build wrote
// stops serve at start within 5 s, with an error that names the file and
// says "older build", and the file is not changed.
func TestServeExitsOnDevelopmentStateFile(t *testing.T) {
	servetest.SkipInShort(t, "builds and execs a binary")

	fixture, err := os.ReadFile(schema5State)
	if err != nil {
		t.Fatal(err)
	}

	state := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(state, fixture, 0o600); err != nil {
		t.Fatal(err)
	}

	servetest.Expect(t, nil, "older state file stops start", func() error {
		return olderStateFileStopsStart(t, state, sha256.Sum256(fixture))
	})
}

func olderStateFileStopsStart(t *testing.T, state string, want [sha256.Size]byte) error {
	const limit = 5 * time.Second

	began := time.Now()

	exit := servetest.StartExpectExit(t, servetest.WithLeg(servetest.LegOther),
		servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP, servetest.OCI),
		servetest.WithPersist("scheduled"), servetest.WithStateFile(state))

	switch {
	case exit.Stopped:
		return fmt.Errorf("%w: %s", errStartedOnOlderFile, exitText(exit))
	case exit.Code == 0:
		return fmt.Errorf("%w: %s", errOlderFileExit0, exit.Output)
	case !strings.Contains(exit.Output, state) || !strings.Contains(exit.Output, "older build"):
		return fmt.Errorf("%w: %s", errOlderFileMessage, exit.Output)
	case time.Since(began) > limit:
		return fmt.Errorf("%w: %s", errOlderFileSlow, time.Since(began))
	}

	got, err := os.ReadFile(state)
	if err != nil {
		return err
	}

	if sha256.Sum256(got) != want {
		return errOlderFileChanged
	}

	return nil
}

// TestPersistRestartPolicy holds the rows that restart serve with --persist.
func TestPersistRestartPolicy(t *testing.T) {
	runPersistRows(t, persistRestartRows())
}

// persistRestartRows are the rows of TestPersistRestartPolicy.
func persistRestartRows() []persistRow {
	return []persistRow{
		{label: "P01", leg: servetest.LegOther, run: persistRefusesCorruptFile},
		{label: "P02", leg: servetest.LegOther, run: persistRefusesOtherSchemas},
		{label: "P03", leg: servetest.LegOther, run: persistRefusesTruncatedFile},
		{label: "P04", leg: servetest.LegAWS, run: persistSavedFileRestores},
		{label: "P06", leg: servetest.LegOther, run: persistRefusesBadServices},
		{label: "P08a", leg: servetest.LegOther, run: persistFailedSaveIsLoud},
		{label: "P08b", leg: servetest.LegAWS, run: persistSkippedSavesAreReported},
		{label: "P11", leg: servetest.LegOther, run: persistKeepsStoppedProviders},
		{label: "P13", leg: servetest.LegOther, run: startRefusesCorruptFile},
		{label: "P15", leg: servetest.LegAWS, run: persistMetadataOnly},
		{label: "P16", leg: servetest.LegAWS, run: persistManualSavesOnlyOnRequest},
	}
}

// persistRefusesCorruptFile: a state file that is not JSON.
func persistRefusesCorruptFile(t *testing.T, on servetest.Option) error {
	return refuseStateFile(t, on, []byte("{ not json"))
}

// persistRefusesOtherSchemas: a state file of an older build (schema
// 4 and 99, the layout before format 6) and one of a newer format version.
func persistRefusesOtherSchemas(t *testing.T, on servetest.Option) error {
	for _, v := range []int{4, 99} {
		if err := refuseStateFile(t, on, fmt.Appendf(nil, `{"schemaVersion": %d, "providers": {}}`, v)); err != nil {
			return fmt.Errorf("schema %d: %w", v, err)
		}
	}

	newer := fmt.Appendf(nil, `{"format": %q, "formatVersion": %d, "providers": {}}`, persist.Format, persist.FormatVersion+1)
	if err := refuseStateFile(t, on, newer); err != nil {
		return fmt.Errorf("format %d: %w", persist.FormatVersion+1, err)
	}

	return nil
}

// persistRefusesTruncatedFile: the first half of a valid state file.
func persistRefusesTruncatedFile(t *testing.T, on servetest.Option) error {
	state := sharedState(t)
	if err := persisttest.WriteState(t.Context(), state, &persist.Capture{}); err != nil {
		return err
	}

	valid, err := os.ReadFile(state)
	if err != nil {
		return err
	}

	return refuseStateFile(t, on, valid[:len(valid)/2])
}

// refuseStateFile starts serve on a state file holding content: serve exits
// non-zero on its own, its output names the file, and the file keeps its
// bytes. A serve that starts anyway is stopped by the harness, and that stop
// would save over the file.
func refuseStateFile(t *testing.T, on servetest.Option, content []byte) error {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return err
	}

	return refuseState(t, on, path)
}

// refuseState starts serve on the state file path: serve exits non-zero on its
// own, its output names the file, and the saved state keeps its bytes.
func refuseState(t *testing.T, on servetest.Option, path string) error {
	before, err := savedBytes(path)
	if err != nil {
		return err
	}

	exit := servetest.StartExpectExit(t, on, servetest.WithProviders(servetest.AWS),
		servetest.WithPersist("scheduled"), servetest.WithStateFile(path))

	if exit.Code == 0 || exit.Stopped {
		return fmt.Errorf("%w: serve on an unreadable state file: %s, want a non-zero exit at start", errStatus, exitText(exit))
	}

	if !strings.Contains(exit.Output, path) {
		return fmt.Errorf("%w: serve's output does not name the state file %s:\n%s", errUnexpected, path, exit.Output)
	}

	after, err := savedBytes(path)
	if err != nil {
		return err
	}

	if !maps.Equal(before, after) {
		return fmt.Errorf("%w: the unreadable state changed: %q, want %q", errMismatch, after, before)
	}

	return nil
}

func exitText(e servetest.Exit) string {
	if e.Stopped {
		return fmt.Sprintf("still running after the wait, exit %d once stopped", e.Code)
	}

	return fmt.Sprintf("exit %d", e.Code)
}

// persistRefusesBadServices: a saved state with one corrupt
// service, and one whose object bodies are gone.
func persistRefusesBadServices(t *testing.T, on servetest.Option) error {
	_, export, err := startWithLiveState(t, on)
	if err != nil {
		return err
	}

	state, err := persist.ReadBundle(bytes.NewReader(export))
	if err != nil {
		return err
	}

	bodiless := sharedState(t)
	if err := persisttest.WriteState(t.Context(), bodiless, state); err != nil {
		return err
	}

	if err := os.RemoveAll(filepath.Join(persist.StateDataDir(bodiless), "bodies")); err != nil {
		return err
	}

	if err := refuseState(t, on, bodiless); err != nil {
		return fmt.Errorf("no bodies: %w", err)
	}

	state.Providers[awsUSEast1]["sqs"] = json.RawMessage(corruptState)

	corrupt := sharedState(t)
	if err := persisttest.WriteState(t.Context(), corrupt, state); err != nil {
		return err
	}

	if err := refuseState(t, on, corrupt); err != nil {
		return fmt.Errorf("corrupt sqs: %w", err)
	}

	return nil
}

const (
	// p08aFailing bounds the wait for two failed saves; a slow machine needs
	// longer than the 150 ms between two of them.
	p08aFailing = 15 * time.Second
	p08aPoll    = 50 * time.Millisecond
	// p08aRecover bounds the wait for health 200 once the state file is saved.
	p08aRecover = 2 * time.Second
)

const (
	p08bWriters = 8
	p08bRun     = 20 * time.Second
	p08bPoll    = 100 * time.Millisecond
	// p08bMaxGap is the longest time between two saves: three intervals, after
	// which a run of skipped saves counts as a problem.
	p08bMaxGap = 3 * time.Second
)

// persistSkippedSavesAreReported: under eight writers a save completes at
// every interval, and health stays 200 and says how many saves were skipped.
func persistSkippedSavesAreReported(t *testing.T, on servetest.Option) error {
	inst := servetest.Start(t, on, servetest.WithProviders(servetest.AWS),
		servetest.WithPersist("scheduled"), servetest.WithFlags("--persist-interval", "1s"))
	ctx := t.Context()
	c, since := awsS3(inst), time.Now()

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("p08b")}); err != nil {
		return err
	}

	inst.WaitSaved(since)

	stop := startChurn(ctx, p08bWriters, func(ctx context.Context, worker, round int) error {
		_, err := c.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String("p08b"), Key: aws.String(fmt.Sprintf("%d/%d", worker, round%100)), Body: strings.NewReader("body"),
		})

		return err
	})

	return errors.Join(savesAndHealthDuring(ctx, inst, p08bRun), stop())
}

// savesAndHealthDuring watches the state file and health for d.
func savesAndHealthDuring(ctx context.Context, inst *servetest.Instance, d time.Duration) error {
	var saved time.Time

	for changed, end := time.Now(), time.Now().Add(d); time.Now().Before(end); time.Sleep(p08bPoll) {
		code, body, err := inst.Admin().Health(ctx)
		if err != nil {
			return err
		}

		if code != http.StatusOK {
			return fmt.Errorf("%w: health %d %s while saves complete, want 200", errStatus, code, body)
		}

		if !strings.Contains(string(body), `"skippedSaves"`) {
			return fmt.Errorf("%w: skippedSaves missing in health: %s", errUnexpected, body)
		}

		fi, err := os.Stat(inst.StateFile)
		if err != nil {
			return err
		}

		if !fi.ModTime().Equal(saved) {
			saved, changed = fi.ModTime(), time.Now()
		}

		if gap := time.Since(changed); gap > p08bMaxGap {
			return fmt.Errorf("%w: no save for %s with an interval of 1s: %s", errUnexpected, gap, body)
		}
	}

	return nil
}

// persistFailedSaveIsLoud: while the state
// directory is read-only every failed save logs an error naming the file and
// /_cloudemu/health answers 503 naming it; once the directory is writable
// again the next save succeeds and health is 200. The container runs as the
// host user, so the same chmod applies in Docker mode.
func persistFailedSaveIsLoud(t *testing.T, on servetest.Option) error {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	inst := servetest.Start(t, on, servetest.WithProviders(servetest.AWS),
		servetest.WithPersist("scheduled"), servetest.WithStateFile(path), servetest.WithFlags("--persist-interval", "150ms"))
	ctx := t.Context()

	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}

	if err := os.Chmod(dir, 0o500); err != nil {
		return err
	}

	t.Cleanup(func() { _ = os.Chmod(dir, fi.Mode().Perm()) })

	logStart := len(inst.Log())

	if _, err := awsS3(inst).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("p08a-unsaved")}); err != nil {
		return err
	}

	if err := waitFailedSaves(ctx, inst, logStart, path); err != nil {
		return err
	}

	since := time.Now()
	if err := os.Chmod(dir, fi.Mode().Perm()); err != nil {
		return err
	}

	inst.WaitSaved(since)

	// health turns 200 right after the save that wrote the file returns.
	deadline := time.Now().Add(p08aRecover)
	for {
		code, body, err := inst.Admin().Health(ctx)
		if err != nil {
			return err
		}

		if code == http.StatusOK {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("%w: health %d %s after a save succeeded, want 200", errStatus, code, body)
		}

		time.Sleep(50 * time.Millisecond)
	}
}

// waitFailedSaves waits until health answers 503 naming the state file and the
// log holds an error for each of two saves: a failed save is tried again.
func waitFailedSaves(ctx context.Context, inst *servetest.Instance, logStart int, path string) error {
	for deadline := time.Now().Add(p08aFailing); ; time.Sleep(p08aPoll) {
		code, body, err := inst.Admin().Health(ctx)
		if err != nil {
			return err
		}

		loud := code == http.StatusServiceUnavailable && strings.Contains(string(body), path)

		n := strings.Count(inst.Log()[logStart:], "error: save state file "+path)
		if loud && n >= 2 {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("%w: health %d %s and %d save errors while saves fail, want 503 naming %s and one error per failed save:\n%s",
				errUnexpected, code, body, n, path, inst.Log()[logStart:])
		}
	}
}

const p11Cluster = "p11"

// persistKeepsStoppedProviders: a run with fewer providers keeps the
// saved state of the others, GCP and the Kubernetes data plane here.
func persistKeepsStoppedProviders(t *testing.T, on servetest.Option) error {
	state, ctx := sharedState(t), t.Context()
	all := []servetest.Cloud{servetest.AWS, servetest.GCP, servetest.K8s}

	inst := servetest.Start(t, persistOn(on, state, all))
	if err := createCarriedBucket(ctx, inst); err != nil {
		return err
	}

	cfg, err := eksCluster(ctx, inst, p11Cluster)
	if err != nil {
		return err
	}

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}

	if _, err := cs.CoreV1().ConfigMaps(metav1.NamespaceDefault).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: p11Cluster},
	}, metav1.CreateOptions{}); err != nil {
		return err
	}

	inst.Stop(servetest.StopGraceful)

	some := servetest.Start(t, persistOn(on, state, []servetest.Cloud{servetest.AWS}))
	if err := putS3Object(ctx, some, p04Bucket, p04Key, p04Body); err != nil {
		return err
	}

	some.Stop(servetest.StopGraceful)

	inst = servetest.Start(t, persistOn(on, state, all))
	if err := carriedBucketExists(ctx, inst); err != nil {
		return err
	}

	cluster, err := eksDescribe(ctx, inst, p11Cluster)
	if err != nil {
		return fmt.Errorf("cluster %w: %w", errNoSavedState, err)
	}

	if cfg, err = eksConfig(cluster); err != nil {
		return err
	}

	if cs, err = kubernetes.NewForConfig(cfg); err != nil {
		return err
	}

	if _, err := cs.CoreV1().ConfigMaps(metav1.NamespaceDefault).Get(ctx, p11Cluster, metav1.GetOptions{}); err != nil {
		return fmt.Errorf("ConfigMap %w: %w", errNoSavedState, err)
	}

	return nil
}

// startRefusesCorruptFile: `cloudemu start --persist` on a run dir
// whose state file is not JSON exits non-zero and prints serve's error, which
// names the file. The instance only supplies the harness's cloudemu binary.
func startRefusesCorruptFile(t *testing.T, on servetest.Option) error {
	inst := servetest.Start(t, on, servetest.WithProviders(servetest.AWS))
	ctx := t.Context()
	home := t.TempDir()
	path := filepath.Join(home, "snapshot.json")

	if err := os.WriteFile(path, []byte("{ not json"), 0o600); err != nil {
		return err
	}

	t.Cleanup(func() { _, _ = inst.CLI(context.Background(), "delete", "--home", home) })

	exit, err := inst.CLI(ctx, "start", "--home", home, "--persist", "--providers", "aws", "--aws-port", servetest.Port(t), "--k8s-port", "")
	if err != nil {
		return err
	}

	if exit.Code == 0 {
		return fmt.Errorf("%w: cloudemu start --persist on a corrupt state file: exit 0, want non-zero", errStatus)
	}

	if !strings.Contains(exit.Output, path) {
		return fmt.Errorf("%w: cloudemu start does not print serve's error naming %s:\n%s", errUnexpected, path, exit.Output)
	}

	return nil
}

const (
	p04Bucket   = "p04-saved"
	p04Restored = "p04-restored"
	p04Key      = "object.txt"
	p04Body     = "written by this build"
)

// persistSavedFileRestores: a state file this build wrote brings the
// state back on the next start. The scheduled save after real writes survives
// a crash, and so does an admin restore with no request after it (the restore
// marks the state dirty on its own).
func persistSavedFileRestores(t *testing.T, on servetest.Option) error {
	inst := servetest.Start(t, on, servetest.WithProviders(servetest.AWS),
		servetest.WithPersist("scheduled"), servetest.WithFlags("--persist-interval", "150ms"))
	ctx := t.Context()

	since := time.Now()
	if err := putS3Object(ctx, inst, p04Bucket, p04Key, p04Body); err != nil {
		return err
	}

	inst.WaitSaved(since)
	inst.Restart(servetest.StopCrash)

	if err := s3ObjectHasBody(ctx, inst, p04Bucket, p04Key, p04Body); err != nil {
		return fmt.Errorf("after a crash restart: %w", err)
	}

	if err := putS3Object(ctx, inst, p04Restored, p04Key, p04Body); err != nil {
		return err
	}

	admin := inst.Admin()

	bundle, err := admin.Export(ctx)
	if err != nil {
		return err
	}

	since = time.Now()
	if err := admin.Reset(ctx); err != nil {
		return err
	}

	inst.WaitSaved(since) // the empty state is on disk before the restore

	since = time.Now()
	if code, body, err := admin.Restore(ctx, bundle); err != nil || code != http.StatusOK {
		return fmt.Errorf("%w: restore = %d %s, %w", errStatus, code, body, err)
	}

	inst.WaitSaved(since)
	inst.Restart(servetest.StopCrash)

	for _, b := range []string{p04Bucket, p04Restored} {
		if err := s3ObjectHasBody(ctx, inst, b, p04Key, p04Body); err != nil {
			return fmt.Errorf("after an admin restore and a crash restart: %w", err)
		}
	}

	return nil
}

const (
	p15Bucket = "p15-metadata"
	p15Key    = "object.txt"
	p15Body   = "body left out of the save"
)

// persistMetadataOnly: with --persist-metadata-only the bucket and the
// object's metadata come back after a restart, and the object is empty, with
// the ETag of an empty object, as docs/persistence.md says.
func persistMetadataOnly(t *testing.T, on servetest.Option) error {
	inst := servetest.Start(t, on, servetest.WithProviders(servetest.AWS),
		servetest.WithPersist("scheduled"), servetest.WithFlags("--persist-metadata-only"))
	ctx := t.Context()
	c := awsS3(inst)

	if err := putS3Object(ctx, inst, p15Bucket, p15Key, p15Body); err != nil {
		return err
	}

	before, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(p15Bucket), Key: aws.String(p15Key)})
	if err != nil {
		return err
	}

	inst.Restart(servetest.StopGraceful)

	c = awsS3(inst)

	after, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(p15Bucket), Key: aws.String(p15Key)})
	if err != nil {
		return fmt.Errorf("object metadata after the restart: %w", err)
	}

	if aws.ToString(after.ETag) != emptyBodyETag || aws.ToString(after.ContentType) != aws.ToString(before.ContentType) ||
		after.Metadata["owner"] != before.Metadata["owner"] {
		return fmt.Errorf("%w: object metadata %s %s %v, want %s %s %v", errMismatch,
			aws.ToString(after.ETag), aws.ToString(after.ContentType), after.Metadata,
			emptyBodyETag, aws.ToString(before.ContentType), before.Metadata)
	}

	body, err := s3ObjectBody(ctx, inst, p15Bucket, p15Key)
	if err != nil {
		return err
	}

	if body != "" {
		return fmt.Errorf("%w: body %q restored, want it left out of a metadata-only save", errMismatch, body)
	}

	return nil
}

const (
	p16Bucket   = "p16-manual"
	p16Snapshot = "p16"
)

// persistManualSavesOnlyOnRequest: the manual strategy saves nothing on
// its own, not even on a graceful stop; only `cloudemu snapshot save` keeps
// the state, and `cloudemu snapshot load` brings it back.
func persistManualSavesOnlyOnRequest(t *testing.T, on servetest.Option) error {
	inst := servetest.Start(t, on, servetest.WithProviders(servetest.AWS),
		servetest.WithPersist("manual"), servetest.WithFlags("--persist-interval", "50ms"))
	ctx := t.Context()

	if _, err := awsS3(inst).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(p16Bucket)}); err != nil {
		return err
	}

	time.Sleep(300 * time.Millisecond) // a wrongly running saver would fire here

	if exit, err := inst.CLI(ctx, "snapshot", "save", p16Snapshot); err != nil || exit.Code != 0 {
		return fmt.Errorf("%w: cloudemu snapshot save = %+v, %w", errStatus, exit, err)
	}

	inst.Restart(servetest.StopGraceful)

	_, err := awsS3(inst).HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(p16Bucket)})
	if err == nil {
		return fmt.Errorf("%w: bucket back after a graceful restart; the manual strategy saved on its own", errMismatch)
	}

	if !errors.Is(notFound(err, "NoSuchBucket", "NotFound"), servetest.ErrNotFound) {
		return err
	}

	if exit, err := inst.CLI(ctx, "snapshot", "load", p16Snapshot); err != nil || exit.Code != 0 {
		return fmt.Errorf("%w: cloudemu snapshot load = %+v, %w", errStatus, exit, err)
	}

	if _, err := awsS3(inst).HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(p16Bucket)}); err != nil {
		return fmt.Errorf("bucket after cloudemu snapshot load: %w", err)
	}

	return nil
}

const (
	p17Instance = "p17-grpc"
	p17Table    = "p17-table"
	// onRequestDebounce is serve's on-request quiet window: a save starts
	// this long after the last write.
	onRequestDebounce = 50 * time.Millisecond
	// p17SaveWait bounds the wait for a save that started to finish, so the
	// crash never cuts one short.
	p17SaveWait = 2 * time.Second
)

// errTableMissing means a table written before a crash was not served after it.
var errTableMissing = errors.New("table missing after crash")

// TestPersistGRPCWritesAreSaved is row P17: under --persist-strategy
// on-request a write that only reaches the gRPC listener (Bigtable admin
// CreateTable) is saved like an HTTP write. After three debounce windows and a
// crash, ListTables still lists the table.
func TestPersistGRPCWritesAreSaved(t *testing.T) {
	runPersistRows(t, []persistRow{{
		label: "P17", leg: servetest.LegGCP, run: persistGRPCWritesSaved,
	}})
}

func persistGRPCWritesSaved(t *testing.T, on servetest.Option) error {
	inst := servetest.Start(t, on, servetest.WithProviders(servetest.GCPGRPC), servetest.WithPersist("on-request"))
	ctx := t.Context()
	since := time.Now()

	instance, err := createGRPCTable(ctx, inst)
	if err != nil {
		return err
	}

	time.Sleep(3 * onRequestDebounce)
	settleSave(inst.StateFile, since)
	inst.Restart(servetest.StopCrash)

	names, err := grpcTableNames(ctx, inst, instance)
	if err != nil {
		return fmt.Errorf("%w: %w", errTableMissing, err)
	}

	if want := instance + "/tables/" + p17Table; !slices.Contains(names, want) {
		return fmt.Errorf("%w: ListTables = %v, want %s", errTableMissing, names, want)
	}

	return nil
}

// createGRPCTable creates a Bigtable instance and a table in it over the gRPC
// listener only, and returns the instance name.
func createGRPCTable(ctx context.Context, inst *servetest.Instance) (string, error) {
	conn, err := bigtableConn(inst)
	if err != nil {
		return "", err
	}

	defer conn.Close()

	if _, err := bigtableInstance(ctx, conn, p17Instance); err != nil {
		return "", err
	}

	instance := bigtableParent + "/instances/" + p17Instance

	_, err = btadminpb.NewBigtableTableAdminClient(conn).CreateTable(ctx, &btadminpb.CreateTableRequest{
		Parent: instance, TableId: p17Table,
		Table: &btadminpb.Table{ColumnFamilies: map[string]*btadminpb.ColumnFamily{"cf1": {}}},
	})

	return instance, err
}

func grpcTableNames(ctx context.Context, inst *servetest.Instance, instance string) ([]string, error) {
	conn, err := bigtableConn(inst)
	if err != nil {
		return nil, err
	}

	defer conn.Close()

	out, err := btadminpb.NewBigtableTableAdminClient(conn).ListTables(ctx, &btadminpb.ListTablesRequest{Parent: instance})
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(out.GetTables()))
	for _, tbl := range out.GetTables() {
		names = append(names, tbl.GetName())
	}

	return names, nil
}

// settleSave waits, up to p17SaveWait, until a save that started after since
// has finished: the state file's mtime is after since and holds over two polls.
// It never fails: with no save the row's own check reports the loss.
func settleSave(path string, since time.Time) {
	const poll = 200 * time.Millisecond

	var (
		last   time.Time
		stable int
	)

	for deadline := time.Now().Add(p17SaveWait); time.Now().Before(deadline) && stable < 2; time.Sleep(poll) {
		fi, err := os.Stat(path)
		if err != nil || !fi.ModTime().After(since) {
			continue
		}

		if fi.ModTime().Equal(last) {
			stable++
		} else {
			last, stable = fi.ModTime(), 0
		}
	}
}

func putS3Object(ctx context.Context, inst *servetest.Instance, bucket, key, body string) error {
	c := awsS3(inst)

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		return err
	}

	_, err := c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(key), Body: strings.NewReader(body),
		ContentType: aws.String("text/plain"), Metadata: map[string]string{"owner": "persist"},
	})

	return err
}

func s3ObjectBody(ctx context.Context, inst *servetest.Instance, bucket, key string) (string, error) {
	out, err := awsS3(inst).GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		return "", fmt.Errorf("GetObject %s/%s: %w", bucket, key, err)
	}

	defer out.Body.Close()

	b, err := io.ReadAll(out.Body)

	return string(b), err
}

func s3ObjectHasBody(ctx context.Context, inst *servetest.Instance, bucket, key, want string) error {
	got, err := s3ObjectBody(ctx, inst, bucket, key)
	if err != nil {
		return err
	}

	if got != want {
		return fmt.Errorf("%w: %s/%s = %q, want %q", errBodyChanged, bucket, key, got, want)
	}

	return nil
}

// TestGuardEveryPersistStrategyRestarts keeps every save strategy serve
// accepts, and --persist-metadata-only, under a restart test: each strategy
// in serverkit's validation switch must be the argument of a WithPersist call
// in this file or in the round-trip runner, and the metadata-only flag the
// argument of a WithFlags call in this file. The flag name is split here so
// the guard's own text never counts as a row.
func TestGuardEveryPersistStrategyRestarts(t *testing.T) {
	const metadataOnlyFlag = "--persist-" + "metadata-only"

	root, err := servetest.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	accepted := acceptedStrategies(t, filepath.Join(root, "server", "serverkit"))
	if len(accepted) == 0 {
		t.Fatal("found no persist strategy in serverkit's validation switch on cfg.PersistStrategy")
	}

	covered := map[string]bool{}
	rowFiles := []string{
		filepath.Join(root, "cmd", "cloudemu", "persist_restart_test.go"),
		filepath.Join(root, "internal", "servetest", "roundtrip.go"),
	}

	for _, path := range rowFiles {
		for _, lit := range stringLiterals(t, path, "WithPersist") {
			covered[lit] = true
		}
	}

	for _, s := range accepted {
		if !covered[s] {
			t.Errorf("persist strategy %q has no restart row: add a WithPersist(%q) row to persist_restart_test.go", s, s)
		}
	}

	if !slices.Contains(stringLiterals(t, rowFiles[0], "WithFlags"), metadataOnlyFlag) {
		t.Errorf("%s has no restart row: add a WithFlags(%q) row to persist_restart_test.go", metadataOnlyFlag, metadataOnlyFlag)
	}
}

// acceptedStrategies returns the string values of the constants serverkit
// lists in its switch on cfg.PersistStrategy.
func acceptedStrategies(t *testing.T, dir string) []string {
	t.Helper()

	consts := map[string]string{}

	var caseNames []string

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}

		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}

		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.ValueSpec:
				for i, name := range x.Names {
					if i < len(x.Values) {
						if v, ok := stringValue(x.Values[i]); ok {
							consts[name.Name] = v
						}
					}
				}
			case *ast.SwitchStmt:
				if sel, ok := x.Tag.(*ast.SelectorExpr); ok && sel.Sel.Name == "PersistStrategy" {
					caseNames = append(caseNames, caseIdents(x)...)
				}
			}

			return true
		})
	}

	out := make([]string, 0, len(caseNames))
	for _, n := range caseNames {
		if v, ok := consts[n]; ok {
			out = append(out, v)
		}
	}

	return out
}

func caseIdents(sw *ast.SwitchStmt) []string {
	var out []string

	for _, stmt := range sw.Body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}

		for _, e := range cc.List {
			if id, ok := e.(*ast.Ident); ok {
				out = append(out, id.Name)
			}
		}
	}

	return out
}

// stringLiterals returns the string literals in path that are arguments of a
// call to a function named fn (any package).
func stringLiterals(t *testing.T, path, fn string) []string {
	t.Helper()

	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	var out []string

	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || calleeName(call) != fn {
			return true
		}

		for _, a := range call.Args {
			if v, ok := stringValue(a); ok {
				out = append(out, v)
			}
		}

		return true
	})

	return out
}

func calleeName(call *ast.CallExpr) string {
	switch f := call.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	default:
		return ""
	}
}

func stringValue(n ast.Node) (string, bool) {
	lit, ok := n.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}

	v, err := strconv.Unquote(lit.Value)

	return v, err == nil
}
