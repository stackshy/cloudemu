//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
)

func TestValidSnapshotName(t *testing.T) {
	ok := []string{"baseline", "v1", "with-users", "a.b_c-1", strings.Repeat("x", 64)}
	for _, n := range ok {
		if !validSnapshotName(n) {
			t.Errorf("validSnapshotName(%q) = false, want true", n)
		}
	}

	bad := []string{"", ".", "..", "a/b", "../etc", "has space", strings.Repeat("x", 65), "a*b"}
	for _, n := range bad {
		if validSnapshotName(n) {
			t.Errorf("validSnapshotName(%q) = true, want false", n)
		}
	}
}

func TestParseSnapshotFlags(t *testing.T) {
	home, force, pos := parseSnapshotFlags([]string{"v1", "--home", "/tmp/h", "--force"})
	if home != "/tmp/h" || !force || len(pos) != 1 || pos[0] != "v1" {
		t.Fatalf("parseSnapshotFlags = %q %v %v", home, force, pos)
	}

	home, force, pos = parseSnapshotFlags([]string{"v2"})
	if home != "" || force || len(pos) != 1 || pos[0] != "v2" {
		t.Fatalf("parseSnapshotFlags(bare) = %q %v %v", home, force, pos)
	}
}

// TestSnapshotRefusesUnknownOptions: an option is never taken for a name.
func TestSnapshotRefusesUnknownOptions(t *testing.T) {
	for _, args := range [][]string{
		{"save", "--help"}, {"load", "-h"}, {"delete", "--forse"}, {"list", "--jsn"}, {"save", "a", "--forse"},
	} {
		dir := t.TempDir()
		kept := keepSnapshot(t, dir, "--forse")

		if err := runSnapshot(append(args, "--home", dir)); !errors.Is(err, errSnapUsage) {
			t.Errorf("runSnapshot(%v) = %v, want the usage", args, err)
		}

		if _, err := os.Stat(kept); err != nil {
			t.Errorf("runSnapshot(%v) touched a snapshot: %v", args, err)
		}
	}
}

// TestSnapshotRefusesHomeWithoutValue: it must not reach the default run dir.
func TestSnapshotRefusesHomeWithoutValue(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir, err := runDir("")
	if err != nil {
		t.Fatal(err)
	}

	kept := keepSnapshot(t, dir, "a")

	for _, home := range [][]string{{"--home"}, {"--home", ""}, {"--home="}, {"-home="}} {
		if err := runSnapshot(append([]string{"delete", "a"}, home...)); !errors.Is(err, errHomeValue) {
			t.Errorf("runSnapshot(delete a %q) = %v, want %v", home, err, errHomeValue)
		}

		if _, err := os.Stat(kept); err != nil {
			t.Errorf("runSnapshot(delete a %q) deleted the snapshot: %v", home, err)
		}
	}
}

// keepSnapshot writes a snapshot file and returns its path.
func keepSnapshot(t *testing.T, dir, name string) string {
	t.Helper()

	p := snapshotFilePath(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), dirPerm); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(p, []byte("{}"), filePerm); err != nil {
		t.Fatal(err)
	}

	return p
}

func TestSnapshotSaveListLoadDelete(t *testing.T) {
	var (
		posted []byte
		asked  string
	)

	bundle, err := persisttest.Export(t.Context(), map[string]persist.Services{"aws": {}}, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			asked = r.URL.Query().Get("name")
			_, _ = w.Write(bundle)

			return
		}

		posted, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"status":"restored"}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	if err := os.WriteFile(endpointsPath(dir), []byte(`{"aws":"`+srv.URL+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// save writes the snapshot file
	if err := snapshotSave(dir, "s1", false); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := os.Stat(snapshotFilePath(dir, "s1")); err != nil {
		t.Fatalf("saved file missing: %v", err)
	}

	if asked != "s1" {
		t.Fatalf("save asked for a snapshot named %q, want s1", asked)
	}

	// a second save without --force is refused
	if err := snapshotSave(dir, "s1", false); !errors.Is(err, errSnapExists) {
		t.Fatalf("save(exists) = %v, want errSnapExists", err)
	}

	// load posts the saved file back to the server
	if err := snapshotLoad(dir, "s1"); err != nil {
		t.Fatalf("load: %v", err)
	}
	if !bytes.Equal(posted, bundle) {
		t.Fatalf("posted snapshot = %s, want the one the server sent", posted)
	}

	// loading a missing snapshot is a clear error
	if err := snapshotLoad(dir, "nope"); !errors.Is(err, errSnapNotFound) {
		t.Fatalf("load(missing) = %v, want errSnapNotFound", err)
	}

	// delete removes it; a second delete reports not found
	if err := snapshotDelete(dir, "s1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := snapshotDelete(dir, "s1"); !errors.Is(err, errSnapNotFound) {
		t.Fatalf("delete(again) = %v, want errSnapNotFound", err)
	}
}

// TestSnapshotSaveRejectsBundleWithoutEnd: a save whose server stopped halfway
// is still valid JSON, but has no end marker. The command fails and installs
// no file.
func TestSnapshotSaveRejectsBundleWithoutEnd(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"format":"cloudemu-snapshot","formatVersion":8,"providers":{}}`))
	}))
	defer srv.Close()

	home := t.TempDir()
	if err := os.WriteFile(endpointsPath(home), []byte(`{"aws":"`+srv.URL+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	servetest.Expect(t, nil, "save", func() error {
		if err := runSnapshot([]string{"save", "cut", "--home", home}); err == nil {
			return fmt.Errorf("%w: exit 0 for a bundle without an end", errUnexpected)
		}

		files, err := os.ReadDir(snapshotsDir(home))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}

		if len(files) > 0 {
			return fmt.Errorf("%w: file installed: %s", errUnexpected, files[0].Name())
		}

		return nil
	})
}

// TestSnapshotListReadsHeaderOnly: list shows the name, time and providers of a
// saved file from its header, also when the rest of the file is damaged.
func TestSnapshotListReadsHeaderOnly(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(snapshotsDir(home), 0o750); err != nil {
		t.Fatal(err)
	}

	const file = `{"format":"cloudemu-snapshot","formatVersion":8,` +
		`"meta":{"name":"torn","createdAt":"2026-01-02T03:04:05Z","providers":["aws","gcp"]},"providers":{"aws":{"s3":{"sta`
	if err := os.WriteFile(snapshotFilePath(home, "torn"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}

	servetest.Expect(t, nil, "list", func() error {
		files, err := os.ReadDir(snapshotsDir(home))
		if err != nil {
			return err
		}

		info, err := files[0].Info()
		if err != nil {
			return err
		}

		name, created, providers := snapshotRow(snapshotsDir(home), files[0], info)
		if name != "torn" || created != "2026-01-02T03:04:05Z" || providers != "aws,gcp" {
			return fmt.Errorf("%w: list failed: %s %s %s", errUnexpected, name, created, providers)
		}

		return nil
	})
}

func TestSnapshotSaveDaemonDown(t *testing.T) {
	dir := t.TempDir() // no endpoints file → daemon considered down
	if err := snapshotSave(dir, "x", false); !errors.Is(err, errSnapDaemonDown) {
		t.Fatalf("save(no daemon) = %v, want errSnapDaemonDown", err)
	}
}

// TestCLISnapshot holds the `cloudemu snapshot` rows, run against a serve
// instance as a user runs them against a daemon.
func TestCLISnapshot(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "CL6", Leg: servetest.LegAWS, Run: cliSnapshot},
		{Name: "CLP3", Leg: servetest.LegAWS, Run: cliSnapshotAfterReset},
		// The instance only supplies the harness's cloudemu binary; the row
		// runs its own daemon with one provider under a private --home.
		{Name: "CL6-oci", Leg: servetest.LegOther, Opts: []servetest.Option{servetest.WithProviders(servetest.OCI)},
			Run: cliSnapshotOnly("oci", ociVCNResource())},
		{Name: "CL6-azure", Leg: servetest.LegAzure, Opts: []servetest.Option{servetest.WithProviders(servetest.Azure)},
			Run: cliSnapshotOnly("azure", azureGroupResource())},
		{Name: "CL6-azure-all-interfaces", Leg: servetest.LegAzure, Opts: []servetest.Option{servetest.WithProviders(servetest.Azure)},
			Run: cliSnapshotAllInterfaces},
	})
}

// cliSnapshotAllInterfaces is CL6 on an Azure-only daemon bound to all
// interfaces, the way serve runs in a container. serve records
// https://0.0.0.0:<port>, and its certificate (the harness one, like a user's
// own) names 127.0.0.1 but not 0.0.0.0, so `cloudemu status`, `snapshot save`
// and `snapshot load` must dial loopback. A resource saved before a reset is
// back after the load.
func cliSnapshotAllInterfaces(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	home := t.TempDir()
	port := servetest.Port(t)
	cert, key := inst.AzureCertFiles()

	t.Cleanup(func() { _, _ = inst.CLI(context.Background(), "delete", "--home", home) })

	if _, err := cloudemuVerb(ctx, inst, "start", "--home", home, "--host", "0.0.0.0", "--providers", "azure",
		"--azure-port", port, "--k8s-port", "", "--tls-cert", cert, "--tls-key", key); err != nil {
		return err
	}

	status, err := cloudemuVerb(ctx, inst, "status", "--home", home)
	if err != nil {
		return err
	}

	base := "https://" + net.JoinHostPort("127.0.0.1", port)
	if !strings.Contains(status, base) || strings.Contains(status, "0.0.0.0") {
		return fmt.Errorf("%w: status = %q, want the endpoint %s", errUnexpected, status, base)
	}

	_, hc, err := daemonClient(home, "azure")
	if err != nil {
		return err
	}

	res := azureGroupResource()

	id, err := res.create(ctx, base, hc)
	if err != nil {
		return err
	}

	if _, err := cloudemuVerb(ctx, inst, "snapshot", "save", "all-interfaces", "--home", home); err != nil {
		return err
	}

	reset, err := daemonCall(ctx, hc, http.MethodPost, base+"/_cloudemu/reset", "", nil)
	if err != nil {
		return err
	}

	if err := reset.want("reset", http.StatusOK, http.StatusNoContent); err != nil {
		return err
	}

	if ok, err := res.read(ctx, base, hc, id); err != nil || ok {
		return fmt.Errorf("%w: %s after the reset: exists %v, %v; want gone", errUnexpected, id, ok, err)
	}

	if _, err := cloudemuVerb(ctx, inst, "snapshot", "load", "all-interfaces", "--home", home); err != nil {
		return err
	}

	if ok, err := res.read(ctx, base, hc, id); err != nil || !ok {
		return fmt.Errorf("%w: %s after snapshot load: exists %v, %v", errUnexpected, id, ok, err)
	}

	return nil
}

// cliSnapshot is CL6: save a snapshot, list it, lose the state, load it back,
// delete it.
func cliSnapshot(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	s3c := awsS3(inst)

	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("cl6-bucket")}); err != nil {
		return fmt.Errorf("CreateBucket: %w", err)
	}

	if _, err := cloudemuVerb(ctx, inst, "snapshot", "save", "cl6"); err != nil {
		return err
	}

	if list, err := cloudemuVerb(ctx, inst, "snapshot", "list"); err != nil || !strings.Contains(list, "cl6") {
		return fmt.Errorf("%w: snapshot list = %q, %v", errUnexpected, list, err)
	}

	if _, err := s3c.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String("cl6-bucket")}); err != nil {
		return fmt.Errorf("DeleteBucket: %w", err)
	}

	if _, err := cloudemuVerb(ctx, inst, "snapshot", "load", "cl6"); err != nil {
		return err
	}

	if _, err := s3c.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String("cl6-bucket")}); err != nil {
		return fmt.Errorf("bucket after snapshot load: %w", err)
	}

	if _, err := cloudemuVerb(ctx, inst, "snapshot", "delete", "cl6"); err != nil {
		return err
	}

	if list, err := cloudemuVerb(ctx, inst, "snapshot", "list"); err != nil || strings.Contains(list, "cl6") {
		return fmt.Errorf("%w: snapshot list after delete = %q, %v", errUnexpected, list, err)
	}

	return nil
}

// cliSnapshotAfterReset is CLP3: a bucket made with the aws CLI survives
// `cloudemu snapshot save`, a reset and `cloudemu snapshot load`.
func cliSnapshotAfterReset(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	awsc := awsCLI(t, inst)

	if _, err := awsc.ok(ctx, "s3", "mb", "s3://clp3-bucket"); err != nil {
		return err
	}

	if _, err := cloudemuVerb(ctx, inst, "snapshot", "save", "clp3"); err != nil {
		return err
	}

	if err := inst.Admin().Reset(ctx); err != nil {
		return err
	}

	ls, err := awsc.ok(ctx, "s3", "ls")
	if err != nil {
		return err
	}

	if strings.Contains(ls, "clp3-bucket") {
		return fmt.Errorf("%w: s3 ls after the reset = %q, want no clp3-bucket", errUnexpected, ls)
	}

	if _, err := cloudemuVerb(ctx, inst, "snapshot", "load", "clp3"); err != nil {
		return err
	}

	if ls, err = awsc.ok(ctx, "s3", "ls"); err != nil {
		return err
	}

	if !strings.Contains(ls, "clp3-bucket") {
		return fmt.Errorf("%w: s3 ls after snapshot load = %q, want clp3-bucket", errUnexpected, ls)
	}

	return nil
}

// daemonResource creates and reads one resource on a daemon's listener.
type daemonResource struct {
	create func(ctx context.Context, base string, hc *http.Client) (string, error)
	// read answers whether the resource exists.
	read func(ctx context.Context, base string, hc *http.Client, id string) (bool, error)
}

// cliSnapshotOnly is CL6 on a daemon that runs only provider: `cloudemu
// snapshot save` and `load` find the control plane on that provider's
// listener (Azure's HTTPS one through the certificate serve writes to the run
// dir). A resource saved before a restart is back after the load.
func cliSnapshotOnly(provider string, res daemonResource) func(t *testing.T, inst *servetest.Instance) error {
	return func(t *testing.T, inst *servetest.Instance) error {
		ctx := t.Context()
		home := t.TempDir()
		start := []string{"start", "--home", home, "--providers", provider, "--" + provider + "-port", servetest.Port(t), "--k8s-port", ""}

		t.Cleanup(func() { _, _ = inst.CLI(context.Background(), "delete", "--home", home) })

		if _, err := cloudemuVerb(ctx, inst, start...); err != nil {
			return err
		}

		base, hc, err := daemonClient(home, provider)
		if err != nil {
			return err
		}

		id, err := res.create(ctx, base, hc)
		if err != nil {
			return err
		}

		if _, err := cloudemuVerb(ctx, inst, "snapshot", "save", "only-"+provider, "--home", home); err != nil {
			return err
		}

		// A new daemon starts empty; the load brings the resource back.
		if _, err := cloudemuVerb(ctx, inst, "stop", "--home", home); err != nil {
			return err
		}

		if _, err := cloudemuVerb(ctx, inst, start...); err != nil {
			return err
		}

		if base, hc, err = daemonClient(home, provider); err != nil { // a restart serves a new certificate
			return err
		}

		if ok, err := res.read(ctx, base, hc, id); err != nil || ok {
			return fmt.Errorf("%w: %s after the restart: exists %v, %v; want gone", errUnexpected, id, ok, err)
		}

		if _, err := cloudemuVerb(ctx, inst, "snapshot", "load", "only-"+provider, "--home", home); err != nil {
			return err
		}

		if ok, err := res.read(ctx, base, hc, id); err != nil || !ok {
			return fmt.Errorf("%w: %s after snapshot load: exists %v, %v", errUnexpected, id, ok, err)
		}

		return nil
	}
}

// daemonClient is the URL of provider's listener on the daemon in home and
// a client for it, trusting the Azure certificate in the run dir.
func daemonClient(home, provider string) (string, *http.Client, error) {
	b, err := os.ReadFile(filepath.Join(home, "endpoints.json"))
	if err != nil {
		return "", nil, err
	}

	var eps map[string]string
	if err := json.Unmarshal(b, &eps); err != nil {
		return "", nil, err
	}

	if eps[provider] == "" {
		return "", nil, fmt.Errorf("%w: no %s endpoint in %s", errUnexpected, provider, b)
	}

	if !strings.HasPrefix(eps[provider], "https://") {
		return eps[provider], &http.Client{Transport: &http.Transport{Proxy: nil}}, nil
	}

	ca, err := os.ReadFile(filepath.Join(home, "azure-cert.pem"))
	if err != nil {
		return "", nil, fmt.Errorf("the certificate of the Azure listener: %w", err)
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return "", nil, fmt.Errorf("%w: azure-cert.pem holds no certificate", errUnexpected)
	}

	return eps[provider], &http.Client{Transport: &http.Transport{
		Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool},
	}}, nil
}

// daemonCall sends one JSON request and reads the answer.
func daemonCall(ctx context.Context, hc *http.Client, method, u, body string, header map[string]string) (*rawResponse, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, strings.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	for k, v := range header {
		req.Header.Set(k, v)
	}

	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	rb, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	return &rawResponse{Status: resp.StatusCode, Header: resp.Header, Body: rb}, nil
}

// ociVCNResource is a VCN in the tenancy compartment.
func ociVCNResource() daemonResource {
	create := func(ctx context.Context, base string, hc *http.Client) (string, error) {
		resp, err := daemonCall(ctx, hc, http.MethodPost, base+"/20160918/vcns",
			`{"compartmentId":"`+config.DefaultTenancyOCID+`","cidrBlock":"10.70.0.0/16","displayName":"cl6-oci"}`, nil)
		if err != nil {
			return "", err
		}

		id, _ := resp.jsonField("id").(string)

		return id, resp.want("CreateVcn", http.StatusOK)
	}

	read := func(ctx context.Context, base string, hc *http.Client, id string) (bool, error) {
		resp, err := daemonCall(ctx, hc, http.MethodGet, base+"/20160918/vcns/"+id, "", nil)
		if err != nil {
			return false, err
		}

		return resp.Status == http.StatusOK, resp.want("GetVcn", http.StatusOK, http.StatusNotFound)
	}

	return daemonResource{create: create, read: read}
}

// azureGroupResource is a resource group in the default subscription.
func azureGroupResource() daemonResource {
	create := func(ctx context.Context, base string, hc *http.Client) (string, error) {
		id := "/subscriptions/" + azureSub + "/resourcegroups/cl6-azure"

		resp, err := daemonCall(ctx, hc, http.MethodPut, base+id+"?api-version=2021-04-01", `{"location":"eastus"}`, armHeaders())
		if err != nil {
			return "", err
		}

		return id, resp.want("create resource group", http.StatusOK, http.StatusCreated)
	}

	read := func(ctx context.Context, base string, hc *http.Client, id string) (bool, error) {
		resp, err := daemonCall(ctx, hc, http.MethodGet, base+id+"?api-version=2021-04-01", "", armHeaders())
		if err != nil {
			return false, err
		}

		return resp.Status == http.StatusOK, resp.want("get resource group", http.StatusOK, http.StatusNotFound)
	}

	return daemonResource{create: create, read: read}
}

// cloudemuVerb runs a cloudemu verb against inst and fails on a non-zero exit.
func cloudemuVerb(ctx context.Context, inst *servetest.Instance, args ...string) (string, error) {
	exit, err := inst.CLI(ctx, args...)
	if err != nil {
		return "", err
	}

	if exit.Code != 0 {
		return exit.Output, fmt.Errorf("%w: cloudemu %s exited %d: %s", errUnexpected, strings.Join(args, " "), exit.Code, exit.Output)
	}

	return exit.Output, nil
}
