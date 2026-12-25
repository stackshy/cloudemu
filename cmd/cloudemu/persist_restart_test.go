//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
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
	inst := servetest.Start(t,
		servetest.WithLeg(servetest.LegAWS),
		servetest.WithProviders(servetest.AWS),
		servetest.WithVolume(),
		servetest.WithPersist("scheduled"),
	)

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

// persistRow is one row of the persistence policy tables (plan 6.2): run
// starts its own instances and returns the row's failure.
type persistRow struct {
	label string
	leg   servetest.Leg
	gap   *servetest.Gap
	run   func(t *testing.T, leg servetest.Leg) error
}

func runPersistRows(t *testing.T, rows []persistRow) {
	t.Helper()

	if testing.Short() {
		t.Skip("builds and execs a binary; skipped in -short")
	}

	for _, r := range rows {
		t.Run(r.label, func(t *testing.T) {
			servetest.Expect(t, r.gap, r.label, func() error { return r.run(t, r.leg) })
		})
	}
}

// TestPersistRestartPolicy holds the rows that restart serve with --persist.
func TestPersistRestartPolicy(t *testing.T) {
	runPersistRows(t, []persistRow{
		{label: "P04", leg: servetest.LegAWS, run: persistSavedFileRestores},
		{label: "P15", leg: servetest.LegAWS, run: persistMetadataOnly},
		{label: "P16", leg: servetest.LegAWS, run: persistManualSavesOnlyOnRequest},
	})
}

const (
	p04Bucket   = "p04-saved"
	p04Restored = "p04-restored"
	p04Key      = "object.txt"
	p04Body     = "written by this build"
)

// persistSavedFileRestores is P04: a state file this build wrote brings the
// state back on the next start. The scheduled save after real writes survives
// a crash, and so does an admin restore with no request after it (the restore
// marks the state dirty on its own).
func persistSavedFileRestores(t *testing.T, leg servetest.Leg) error {
	inst := servetest.Start(t, servetest.WithLeg(leg), servetest.WithProviders(servetest.AWS),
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

// persistMetadataOnly is P15: with --persist-metadata-only the bucket and the
// object's metadata come back after a restart, and the body is left out, as
// docs/persistence.md says.
func persistMetadataOnly(t *testing.T, leg servetest.Leg) error {
	inst := servetest.Start(t, servetest.WithLeg(leg), servetest.WithProviders(servetest.AWS),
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

	if aws.ToString(after.ETag) != aws.ToString(before.ETag) || aws.ToString(after.ContentType) != aws.ToString(before.ContentType) ||
		after.Metadata["owner"] != before.Metadata["owner"] {
		return fmt.Errorf("%w: object metadata %s %s %v, want %s %s %v", errMismatch,
			aws.ToString(after.ETag), aws.ToString(after.ContentType), after.Metadata,
			aws.ToString(before.ETag), aws.ToString(before.ContentType), before.Metadata)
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

// persistManualSavesOnlyOnRequest is P16: the manual strategy saves nothing on
// its own, not even on a graceful stop; only `cloudemu snapshot save` keeps
// the state, and `cloudemu snapshot load` brings it back.
func persistManualSavesOnlyOnRequest(t *testing.T, leg servetest.Leg) error {
	inst := servetest.Start(t, servetest.WithLeg(leg), servetest.WithProviders(servetest.AWS),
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
