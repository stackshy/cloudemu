package persist

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/atomicfile"
)

// StateFormat names the manifest of a state directory: the file --state-file
// names. Its version is FormatVersion, like that of a bundle.
const StateFormat = "cloudemu-state"

// ErrBundle means the state file is a bundle, which has to be loaded instead.
var ErrBundle = errors.New("this is a snapshot bundle, not a state file; " +
	"start with another --state-file and load it with `cloudemu snapshot load` or POST /_cloudemu/snapshot")

// manifest names the files that make up the saved state. Replacing it is what
// commits a save.
type manifest struct {
	Format          string                           `json:"format"`
	FormatVersion   int                              `json:"formatVersion"`
	CloudemuVersion string                           `json:"cloudemuVersion,omitempty"`
	SavedAt         string                           `json:"savedAt,omitempty"`
	IDCounter       uint64                           `json:"idCounter"`
	Providers       map[string]map[string]segmentRef `json:"providers"`
}

// fingerprint tells whether the manifest on disk is the one last seen.
type fingerprint struct {
	exists bool
	sum    [sha256.Size]byte
}

func fingerprintOf(file string) (fingerprint, error) {
	raw, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return fingerprint{}, nil
	}

	return fingerprint{exists: true, sum: sha256.Sum256(raw)}, err
}

// readManifest returns the manifest in file, or nil when there is none or the
// file has no bytes.
func readManifest(file string) (*manifest, fingerprint, error) {
	f, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fingerprint{}, nil
	}

	if err != nil {
		return nil, fingerprint{}, err
	}

	defer f.Close()

	// A bundle can be as large as the whole state, so look before reading it.
	err = refuseBundle(f)
	if err != nil {
		return nil, fingerprint{}, err
	}

	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, fingerprint{}, err
	}

	seen := fingerprint{exists: true, sum: sha256.Sum256(raw)}
	if len(raw) == 0 {
		return nil, seen, nil
	}

	m, err := parseManifest(raw)

	return m, seen, err
}

// refuseBundle fails when f holds a bundle or the state of an older build. It
// leaves f at its start.
func refuseBundle(f io.ReadSeeker) error {
	b := newBundleReader(f)
	b.headerOnly = true

	err := b.read()

	switch {
	case errors.Is(err, ErrOlderBuild):
		return err
	case b.format == Format && b.version == FormatVersion:
		return ErrBundle
	case b.format == Format && err != nil:
		return err
	}

	_, err = f.Seek(0, io.SeekStart)

	return err
}

func parseManifest(raw []byte) (*manifest, error) {
	var head struct {
		Format        string `json:"format"`
		FormatVersion int    `json:"formatVersion"`
	}

	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, fmt.Errorf("%w: %w", errParse, err)
	}

	if head.Format != StateFormat || head.FormatVersion != FormatVersion {
		return nil, fmt.Errorf("%w: format %q version %d; this build reads %q version %d",
			ErrFormat, head.Format, head.FormatVersion, StateFormat, FormatVersion)
	}

	var m manifest

	// A name nobody knows is a damaged one, and what it held would be lost.
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%w: %w", errParse, err)
	}

	return &m, m.check()
}

// check makes sure every name in m is one Save gives, so none points out of
// the data directory.
func (m *manifest) check() error {
	if m.Providers == nil {
		return fmt.Errorf("%w: it has no providers", ErrDamaged)
	}

	for provider, services := range m.Providers {
		for service, ref := range services {
			if !isName(provider) || !isName(service) || !isDigest(ref.SHA256) || ref.File != segmentFile(provider, service, ref.SHA256) {
				return fmt.Errorf("%w: %s/%s names the file %q", ErrDamaged, provider, service, ref.File)
			}
		}
	}

	return nil
}

func isName(s string) bool { return !strings.ContainsAny(s, `/\`) && filepath.IsLocal(s) }

// write replaces file with m and returns its fingerprint.
func (m *manifest) write(file string) (fingerprint, error) {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fingerprint{}, err
	}

	raw = append(raw, '\n')

	return fingerprint{exists: true, sum: sha256.Sum256(raw)}, atomicfile.Write(file, func(w io.Writer) error {
		_, err := w.Write(raw)

		return err
	})
}
