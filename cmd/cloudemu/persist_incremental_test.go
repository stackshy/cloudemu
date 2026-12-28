//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const (
	incrementalBucket = "incremental"
	incrementalBody   = "saved before the restart"
	incrementalWrites = 10
	incrementalBlobMB = 20

	carriedBucket = "carried-gcs"

	// stateChangedWait bounds the wait for a save to notice that somebody else
	// wrote the state file.
	stateChangedWait = 10 * time.Second
)

var (
	errRewritten    = errors.New("body rewritten")
	errBodyMissing  = errors.New("body missing")
	errOverwritten  = errors.New("state file overwritten")
	errStartedOn    = errors.New("exit 0: serve started on it")
	errNoSavedState = errors.New("missing after the restart")
)

// savedFile is one file of the saved state. A file that was replaced is
// another one, whatever its size and time are.
type savedFile struct {
	info fs.FileInfo
}

// savedFiles returns the files of the state saved at path by name: the state
// file, and the data directory when there is one.
func savedFiles(path string) (map[string]savedFile, error) {
	out := map[string]savedFile{}

	for _, root := range []string{path, path + ".d"} {
		err := filepath.WalkDir(root, func(file string, e fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // a save removes files while this looks
			}

			if err != nil || e.IsDir() {
				return err
			}

			info, err := e.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}

			out[file] = savedFile{info: info}

			return err
		})
		if err != nil {
			return nil, err
		}
	}

	return out, nil
}

// savedBytes returns the content of the files of the state saved at path.
func savedBytes(path string) (map[string]string, error) {
	files, err := savedFiles(path)
	if err != nil {
		return nil, err
	}

	out := make(map[string]string, len(files))

	for name := range files {
		b, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}

		out[name] = string(b)
	}

	return out, nil
}

// writtenBytes is the size of the files of after that are not in before.
func writtenBytes(before, after map[string]savedFile) int64 {
	var n int64

	for name, f := range after {
		old, ok := before[name]
		if !ok || !os.SameFile(old.info, f.info) || !old.info.ModTime().Equal(f.info.ModTime()) {
			n += f.info.Size()
		}
	}

	return n
}

// sharedState returns the state file of a row that starts more than one serve
// on it.
func sharedState(t *testing.T) string {
	t.Helper()

	return filepath.Join(t.TempDir(), "state.json")
}

// persistOn is a serve of clouds that saves to state soon after every write.
func persistOn(on servetest.Option, state string, clouds []servetest.Cloud, flags ...string) servetest.Option {
	return servetest.Options(on, servetest.WithProviders(clouds...), servetest.WithPersist("scheduled"),
		servetest.WithStateFile(state), servetest.WithFlags(append([]string{"--persist-interval", "150ms"}, flags...)...))
}

// runPersistCase runs run as the one row of a test.
func runPersistCase(t *testing.T, leg servetest.Leg, run func(*testing.T, servetest.Option) error) {
	t.Helper()

	servetest.SkipInShort(t, "builds and execs a binary")
	servetest.Expect(t, nil, t.Name(), func() error { return run(t, servetest.WithLeg(leg)) })
}

// TestUnchangedBodiesNeverRewritten: a save after a small write does not write
// the 20 MB blob again that is saved already.
func TestUnchangedBodiesNeverRewritten(t *testing.T) {
	runPersistCase(t, servetest.LegOther, unchangedBodiesStay)
}

func unchangedBodiesStay(t *testing.T, on servetest.Option) error {
	state := sharedState(t)
	inst := servetest.Start(t, persistOn(on, state, []servetest.Cloud{servetest.AWS, servetest.Azure}))
	ctx := t.Context()
	since := time.Now()

	body := make([]byte, incrementalBlobMB*mebibyte)
	if _, err := rand.Read(body); err != nil {
		return err
	}

	blobs, err := azBlobClient(inst)
	if err != nil {
		return err
	}

	if _, err := blobs.CreateContainer(ctx, incrementalBucket, nil); err != nil {
		return fmt.Errorf("CreateContainer: %w", err)
	}

	if _, err := blobs.UploadBuffer(ctx, incrementalBucket, "large", body, nil); err != nil {
		return fmt.Errorf("UploadBuffer: %w", err)
	}

	if _, err := awsS3(inst).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(incrementalBucket)}); err != nil {
		return err
	}

	inst.WaitSaved(since)

	for i := range incrementalWrites {
		before, err := savedFiles(state)
		if err != nil {
			return err
		}

		since = time.Now()
		if err := putIncremental(ctx, inst, fmt.Sprint(i)); err != nil {
			return err
		}

		inst.WaitSaved(since)

		after, err := savedFiles(state)
		if err != nil {
			return err
		}

		if n := writtenBytes(before, after); n >= int64(len(body)) {
			return fmt.Errorf("%w: a save after a write of %d bytes wrote %d", errRewritten, len(incrementalBody), n)
		}
	}

	return nil
}

func putIncremental(ctx context.Context, inst *servetest.Instance, key string) error {
	_, err := awsS3(inst).PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(incrementalBucket), Key: aws.String(key), Body: strings.NewReader(incrementalBody),
	})

	return err
}

// TestMetadataOnlyKeepsSavedBodies: a serve with --persist-metadata-only on a
// state that was saved with bodies saves no new body and keeps the ones that
// are there.
func TestMetadataOnlyKeepsSavedBodies(t *testing.T) {
	runPersistCase(t, servetest.LegAWS, metadataOnlyKeepsBodies)
}

func metadataOnlyKeepsBodies(t *testing.T, on servetest.Option) error {
	state, ctx, clouds := sharedState(t), t.Context(), []servetest.Cloud{servetest.AWS}

	full := servetest.Start(t, persistOn(on, state, clouds))
	if err := putS3Object(ctx, full, incrementalBucket, "kept", incrementalBody); err != nil {
		return err
	}

	full.Stop(servetest.StopGraceful)

	metadata := servetest.Start(t, persistOn(on, state, clouds, "--persist-metadata-only"))
	if err := putIncremental(ctx, metadata, "left-out"); err != nil {
		return err
	}

	metadata.Stop(servetest.StopGraceful)

	inst := servetest.Start(t, persistOn(on, state, clouds))

	if err := s3ObjectHasBody(ctx, inst, incrementalBucket, "kept", incrementalBody); err != nil {
		return fmt.Errorf("%w: %w", errBodyMissing, err)
	}

	return s3ObjectHasBody(ctx, inst, incrementalBucket, "left-out", "")
}

// TestSecondServerRefusesStateInUse: two servers on one state would save over
// each other, so the second one does not start.
func TestSecondServerRefusesStateInUse(t *testing.T) {
	runPersistCase(t, servetest.LegOther, secondServerRefuses)
}

func secondServerRefuses(t *testing.T, on servetest.Option) error {
	state, clouds := sharedState(t), []servetest.Cloud{servetest.AWS}
	first := servetest.Start(t, persistOn(on, state, clouds))

	exit := servetest.StartExpectExit(t, persistOn(on, state, clouds))
	if err := refusedState(exit, state, "in use by another cloudemu server; nothing was changed: stop the other server"); err != nil {
		return err
	}

	if err := putS3Object(t.Context(), first, incrementalBucket, "k", incrementalBody); err != nil {
		return fmt.Errorf("the first server after the second one was refused: %w", err)
	}

	first.Restart(servetest.StopGraceful)

	return s3ObjectHasBody(t.Context(), first, incrementalBucket, "k", incrementalBody)
}

// refusedState checks that serve exited at start with an error that names the
// state file and says why.
func refusedState(exit servetest.Exit, state, why string) error {
	if exit.Code == 0 || exit.Stopped {
		return fmt.Errorf("%w: %s (%s)", errStartedOn, state, exitText(exit))
	}

	if !strings.Contains(exit.Output, state) || !strings.Contains(exit.Output, why) {
		return fmt.Errorf("%w: the start error does not name %s and say %q:\n%s", errUnexpected, state, why, exit.Output)
	}

	return nil
}

// TestStateFileChangedOnDiskIsNotOverwritten: when something else wrote the
// state file, saves fail loudly and leave it alone, also the one on stop.
func TestStateFileChangedOnDiskIsNotOverwritten(t *testing.T) {
	runPersistCase(t, servetest.LegOther, changedStateFileStays)
}

func changedStateFileStays(t *testing.T, on servetest.Option) error {
	state, ctx, theirs := sharedState(t), t.Context(), []byte("written by somebody else\n")
	inst := servetest.Start(t, persistOn(on, state, []servetest.Cloud{servetest.AWS}))

	since := time.Now()
	if err := putS3Object(ctx, inst, incrementalBucket, "k", incrementalBody); err != nil {
		return err
	}

	inst.WaitSaved(since)

	if err := os.WriteFile(state, theirs, 0o600); err != nil {
		return err
	}

	if err := putIncremental(ctx, inst, "k2"); err != nil {
		return err
	}

	if err := healthTurnsBad(ctx, inst, state); err != nil {
		return err
	}

	if exit := inst.Stop(servetest.StopGraceful); exit.Code == 0 {
		return fmt.Errorf("%w: exit 0 although the state was not saved on stop", errStatus)
	}

	got, err := os.ReadFile(state)
	if err != nil {
		return err
	}

	if !bytes.Equal(got, theirs) {
		return fmt.Errorf("%w: %.80q", errOverwritten, got)
	}

	return nil
}

// healthTurnsBad waits until health is 503 and names the state file.
func healthTurnsBad(ctx context.Context, inst *servetest.Instance, state string) error {
	for deadline := time.Now().Add(stateChangedWait); ; time.Sleep(50 * time.Millisecond) {
		code, body, err := inst.Admin().Health(ctx)
		if err != nil {
			return err
		}

		if code == http.StatusServiceUnavailable && strings.Contains(string(body), state) {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("%w: health %d %s, want 503 naming %s", errStatus, code, body, state)
		}
	}
}

// TestBundleAsStateFileFailsWithInstructions: an export is no state file. A
// start on one fails, says how to load it and leaves it alone.
func TestBundleAsStateFileFailsWithInstructions(t *testing.T) {
	runPersistCase(t, servetest.LegOther, bundleIsNoStateFile)
}

func bundleIsNoStateFile(t *testing.T, on servetest.Option) error {
	clouds := []servetest.Cloud{servetest.AWS}

	bundle, err := servetest.Start(t, on, servetest.WithProviders(clouds...)).Admin().Export(t.Context())
	if err != nil {
		return err
	}

	state := sharedState(t)
	if err := os.WriteFile(state, bundle, 0o600); err != nil {
		return err
	}

	exit := servetest.StartExpectExit(t, persistOn(on, state, clouds))
	if err := refusedState(exit, state, "cloudemu snapshot load"); err != nil {
		return err
	}

	files, err := savedBytes(state)
	if err != nil {
		return err
	}

	if len(files) != 1 || files[state] != string(bundle) {
		return fmt.Errorf("%w: a refused start changed the state, which is %d files now", errMismatch, len(files))
	}

	return nil
}

// TestSingleFileBindMountRefused: a state file that is a bind mount of its own
// cannot be replaced, so every save would fail. The start says so instead, also
// when the file is on the file system of the volume around it. Docker mode only.
func TestSingleFileBindMountRefused(t *testing.T) {
	runPersistCase(t, servetest.LegOther, singleFileMountRefused)
}

func singleFileMountRefused(t *testing.T, _ servetest.Option) error {
	const why = "mount the directory, not the file"

	state := sharedState(t)
	if err := os.WriteFile(state, nil, 0o600); err != nil {
		return err
	}

	user := []string{"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "-v", state + ":" + stateInContainer}
	if err := containerRefusesState(t, user, why); err != nil {
		return err
	}

	// Every user may use this one, so only the mount is in the way.
	open := filepath.Join(t.TempDir(), "open.json")
	if err := errors.Join(os.WriteFile(open, nil, 0o600), os.Chmod(open, 0o666)); err != nil {
		return err
	}

	if err := containerRefusesState(t, []string{"-v", "/data", "-v", open + ":" + stateInContainer}, why); err != nil {
		return fmt.Errorf("over a volume: %w", err)
	}

	return nil
}

// TestBindDirectoryOfAnotherUserRefused: the user of the image cannot write to a
// directory of the host. The start names the cause and the way out, and does not
// tell the user to delete a state. Docker mode only.
func TestBindDirectoryOfAnotherUserRefused(t *testing.T) {
	runPersistCase(t, servetest.LegOther, bindDirectoryRefused)
}

func bindDirectoryRefused(t *testing.T, _ servetest.Option) error {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		return err
	}

	if err := containerRefusesState(t, []string{"-v", dir + ":/data"}, "--user"); err != nil {
		return err
	}

	user := fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
	if err := containerRefusesState(t, []string{"--user", user, "-v", dir + ":/data:ro"}, "not read-only"); err != nil {
		return fmt.Errorf("read-only: %w", err)
	}

	return nil
}

const stateInContainer = "/data/state.json"

// containerRefusesState runs serve with options on the state file
// stateInContainer. Its error has to say why and not to delete anything.
func containerRefusesState(t *testing.T, options []string, why string) error {
	ctr := servetest.StartDockerCommand(t, servetest.LegOther, servetest.ImagePlain, servetest.DockerCommand{
		Images:  servetest.ImagesBoth,
		Options: options,
		Args:    servetest.ServeArgs("--host", "0.0.0.0", "--persist", "--state-file", stateInContainer),
	})

	var logs string

	for deadline := time.Now().Add(stateChangedWait); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		var err error
		if logs, err = ctr.Logs(); err != nil {
			return err
		}

		if strings.Contains(logs, stateInContainer) && strings.Contains(logs, why) {
			if strings.Contains(logs, "delete") {
				return fmt.Errorf("%w: the error says to delete the state:\n%s", errUnexpected, logs)
			}

			return nil
		}
	}

	return fmt.Errorf("%w: %v: no error with %q:\n%s", errStartedOn, options, why, logs)
}

// TestResetLeavesCarriedStateAlone: a reset empties the providers that run. The
// saved state of the others is still there when they run again.
func TestResetLeavesCarriedStateAlone(t *testing.T) {
	runPersistCase(t, servetest.LegOther, resetLeavesCarriedState)
}

func resetLeavesCarriedState(t *testing.T, on servetest.Option) error {
	state, ctx := sharedState(t), t.Context()
	both, one := []servetest.Cloud{servetest.AWS, servetest.GCP}, []servetest.Cloud{servetest.AWS}

	all := servetest.Start(t, persistOn(on, state, both))
	if err := errors.Join(putS3Object(ctx, all, incrementalBucket, "k", incrementalBody), createCarriedBucket(ctx, all)); err != nil {
		return err
	}

	all.Stop(servetest.StopGraceful)

	some := servetest.Start(t, persistOn(on, state, one))
	if err := some.Admin().Reset(ctx); err != nil {
		return err
	}

	some.Stop(servetest.StopGraceful)

	inst := servetest.Start(t, persistOn(on, state, both))
	if err := carriedBucketExists(ctx, inst); err != nil {
		return err
	}

	_, err := awsS3(inst).HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(incrementalBucket)})
	if !errors.Is(notFound(err, "NoSuchBucket", "NotFound"), servetest.ErrNotFound) {
		return fmt.Errorf("%w: HeadBucket = %w, want the S3 bucket gone after the reset", errMismatch, err)
	}

	return nil
}

func createCarriedBucket(ctx context.Context, inst *servetest.Instance) error {
	if err := gcpEnsureProject(ctx, inst, gcpProject); err != nil {
		return err
	}

	c, err := gcsClient(ctx, inst)
	if err != nil {
		return err
	}

	defer c.Close()

	return c.Bucket(carriedBucket).Create(ctx, gcpProject, nil)
}

func carriedBucketExists(ctx context.Context, inst *servetest.Instance) error {
	c, err := gcsClient(ctx, inst)
	if err != nil {
		return err
	}

	defer c.Close()

	if _, err := c.Bucket(carriedBucket).Attrs(ctx); err != nil {
		return fmt.Errorf("GCS bucket %w: %w", errNoSavedState, err)
	}

	return nil
}
