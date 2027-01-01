//go:build unix

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/atomicfile"
	"github.com/stackshy/cloudemu/v2/persist"
)

const (
	// jsonContentType is the content type of a JSON request body.
	jsonContentType = "application/json"

	snapshotsDirName = "snapshots"
	snapHTTPTimeout  = 30 * time.Second
	// snapStreamTimeout is for a whole save or load. Their size has no limit.
	snapStreamTimeout = 10 * time.Minute
	// maxSnapAnswer bounds how much of a refusal is read and printed.
	maxSnapAnswer = 1 << 20

	// snapSaveTries is how often save asks a server whose writers are busy, and
	// snapSaveWait the wait between two tries, the Retry-After of the server.
	snapSaveTries = 4
	snapSaveWait  = time.Second
)

var snapNameRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Sentinel errors so callers (and err113) get static, wrappable failures.
var (
	errSnapUsage      = errors.New("usage: cloudemu snapshot <save|load|list|delete> [name] [--home dir] [--force]")
	errSnapName       = errors.New("snapshot name must be 1-64 chars of [A-Za-z0-9._-], excluding the reserved dot and double-dot")
	errSnapExists     = errors.New("snapshot already exists (pass --force to overwrite)")
	errSnapNotFound   = errors.New("snapshot not found")
	errSnapNoEndpoint = errors.New("no listener to reach the control plane: run aws, gcp or oci, " +
		"or azure with --azure-cert-file (cloudemu start sets it)")
	errSnapAdminOff   = errors.New("the server's control plane is disabled (started with --admin=false)")
	errSnapDaemonDown = errors.New("cloudemu is not running (snapshot save/load need a running server)")
	errSnapServer     = errors.New("snapshot request failed")
	errSnapBusy       = fmt.Errorf("%w: the server was busy", errSnapServer)
)

func snapshotsDir(dir string) string        { return filepath.Join(dir, snapshotsDirName) }
func snapshotFilePath(dir, n string) string { return filepath.Join(snapshotsDir(dir), n+".json") }

func validSnapshotName(name string) bool {
	return name != "." && name != ".." && snapNameRE.MatchString(name)
}

// parseSnapshotFlags splits --home / --force out of args, returning the
// remaining positional args.
func parseSnapshotFlags(args []string) (home string, force bool, pos []string) {
	home, rest := splitHomeFlag(args)
	pos = make([]string, 0, len(rest))

	for _, a := range rest {
		if a == "--force" || a == "-force" {
			force = true

			continue
		}

		pos = append(pos, a)
	}

	return home, force, pos
}

// runSnapshot dispatches the snapshot save/load/list/delete subcommands.
func runSnapshot(args []string) error {
	if len(args) == 0 {
		return errSnapUsage
	}

	if homeWithoutValue(args[1:]) {
		return errHomeValue
	}

	home, force, pos := parseSnapshotFlags(args[1:])

	// What is left with a dash is an unknown option, not the name of a snapshot.
	for _, a := range pos {
		if strings.HasPrefix(a, "-") {
			return errSnapUsage
		}
	}

	dir, err := runDir(home)
	if err != nil {
		return err
	}

	switch args[0] {
	case "save":
		return withName(pos, func(n string) error { return snapshotSave(dir, n, force) })
	case "load":
		return withName(pos, func(n string) error { return snapshotLoad(dir, n) })
	case "delete":
		return withName(pos, func(n string) error { return snapshotDelete(dir, n) })
	case "list":
		return snapshotList(dir)
	default:
		return errSnapUsage
	}
}

// withName runs fn with the single positional name, or returns a usage error.
func withName(pos []string, fn func(string) error) error {
	if len(pos) != 1 {
		return errSnapUsage
	}

	return fn(pos[0])
}

func snapshotSave(dir, name string, force bool) error {
	if !validSnapshotName(name) {
		return errSnapName
	}

	path := snapshotFilePath(dir, name)
	if !force {
		if _, err := os.Stat(path); err == nil {
			return errSnapExists
		}
	}

	api, err := newAdminAPI(dir)
	if err != nil {
		return err
	}

	meta, err := downloadSnapshot(api, name, path)

	for try := 1; errors.Is(err, errSnapBusy) && try < snapSaveTries; try++ {
		time.Sleep(snapSaveWait)

		meta, err = downloadSnapshot(api, name, path)
	}

	if err != nil {
		return err
	}

	fmt.Printf("saved snapshot %q (providers: %s)\n", name, strings.Join(meta.Providers, ", "))

	return nil
}

// downloadSnapshot saves the server's state as the file path while it arrives.
// The file is there only when the server sent a whole bundle.
func downloadSnapshot(api adminAPI, name, path string) (meta persist.Meta, err error) {
	from := "snapshot?" + url.Values{"name": {name}}.Encode()

	err = api.stream(snapStreamTimeout, http.MethodGet, from, nil, "", func(resp *http.Response) error {
		if stErr := snapshotStatus(resp); stErr != nil {
			return stErr
		}

		return atomicfile.Write(path, func(w io.Writer) (fillErr error) {
			if meta, fillErr = persist.VerifyBundle(io.TeeReader(resp.Body, w)); fillErr != nil {
				return fmt.Errorf("snapshot from server: %w", fillErr)
			}

			return nil
		})
	})

	return meta, err
}

func snapshotLoad(dir, name string) error {
	if !validSnapshotName(name) {
		return errSnapName
	}

	file, err := os.Open(snapshotFilePath(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return errSnapNotFound
	}

	if err != nil {
		return err
	}

	defer file.Close()

	api, err := newAdminAPI(dir)
	if err != nil {
		return err
	}

	var loaded struct {
		Warnings []string `json:"warnings"`
	}

	err = api.stream(snapStreamTimeout, http.MethodPost, "snapshot", file, jsonContentType, func(resp *http.Response) error {
		if stErr := snapshotStatus(resp); stErr != nil {
			return stErr
		}

		if decErr := json.NewDecoder(resp.Body).Decode(&loaded); decErr != nil {
			return fmt.Errorf("answer from server: %w", decErr)
		}

		return nil
	})
	if err != nil {
		return err
	}

	fmt.Printf("loaded snapshot %q\n", name)

	for _, w := range loaded.Warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}

	return nil
}

func snapshotDelete(dir, name string) error {
	if !validSnapshotName(name) {
		return errSnapName
	}

	err := os.Remove(snapshotFilePath(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return errSnapNotFound
	}

	if err != nil {
		return err
	}

	fmt.Printf("deleted snapshot %q\n", name)

	return nil
}

func snapshotList(dir string) error {
	entries, err := os.ReadDir(snapshotsDir(dir))
	if errors.Is(err, os.ErrNotExist) {
		fmt.Println("no snapshots")

		return nil
	}

	if err != nil {
		return err
	}

	printed := 0

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}

		info, iErr := e.Info()
		if iErr != nil {
			return iErr
		}

		if printed == 0 {
			fmt.Printf("%-24s %-20s %-18s %10s\n", "NAME", "CREATED", "PROVIDERS", "SIZE")
		}

		name, created, providers := snapshotRow(snapshotsDir(dir), e, info)
		fmt.Printf("%-24s %-20s %-18s %10d\n", name, created, providers, info.Size())

		printed++
	}

	if printed == 0 {
		fmt.Println("no snapshots")
	}

	return nil
}

// snapshotRow derives the display columns for one snapshot file, preferring the
// stored Meta header (accurate created-at + captured providers) and falling
// back to the filename / file mtime when Meta is absent or unreadable.
func snapshotRow(dir string, e os.DirEntry, info os.FileInfo) (name, created, providers string) {
	name = strings.TrimSuffix(e.Name(), ".json")
	created = info.ModTime().UTC().Format(time.DateTime)
	providers = "-"

	meta := readSnapshotMeta(filepath.Join(dir, e.Name()))

	if meta.Name != "" {
		name = meta.Name
	}

	if meta.CreatedAt != "" {
		created = meta.CreatedAt
	}

	if len(meta.Providers) > 0 {
		providers = strings.Join(meta.Providers, ",")
	}

	return name, created, providers
}

// readSnapshotMeta returns the meta at the start of a snapshot file, or an
// empty one when there is none.
func readSnapshotMeta(path string) persist.Meta {
	f, err := os.Open(path)
	if err != nil {
		return persist.Meta{}
	}
	defer f.Close()

	meta, err := persist.ReadBundleMeta(f)
	if err != nil {
		return persist.Meta{}
	}

	return meta
}

// snapshotStatus returns the error of an answer that is not 200.
func snapshotStatus(resp *http.Response) error {
	cause := errSnapServer

	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusServiceUnavailable:
		cause = errSnapBusy
	}

	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxSnapAnswer))
	if err != nil {
		return fmt.Errorf("%w: %s: %w", cause, resp.Status, err)
	}

	return fmt.Errorf("%w: %s: %s", cause, resp.Status, serverFailures(answer))
}

// serverFailures is the readable form of a refused snapshot request: one line
// per part that did not load when the server lists them, else the answer.
func serverFailures(answer []byte) string {
	var refused struct {
		Failures []string `json:"failures"`
	}

	if err := json.Unmarshal(answer, &refused); err != nil || len(refused.Failures) == 0 {
		return strings.TrimSpace(string(answer))
	}

	return "the snapshot does not load and nothing was changed:\n  " + strings.Join(refused.Failures, "\n  ")
}
