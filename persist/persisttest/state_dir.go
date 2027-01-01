package persisttest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
)

// ReadState reads the state directory of the state file file without locking
// it, also while a server uses it. It checks every hash, so a state it returns
// is whole, and fails when the directory holds a file the state does not name.
func ReadState(file string) (*persist.Capture, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}

	var manifest struct {
		Format    string
		IDCounter uint64
		Providers map[string]map[string]struct{ File, SHA256 string }
	}

	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, err
	}

	if manifest.Format != persist.StateFormat {
		return nil, fmt.Errorf("%w: format %q", errState, manifest.Format)
	}

	c := &persist.Capture{IDCounter: manifest.IDCounter, Providers: map[string]persist.Segments{}, Bodies: snapshot.BodyTable{}}
	data := persist.StateDataDir(file)
	used := map[string]bool{"LOCK": true}

	for provider, services := range manifest.Providers {
		c.Providers[provider] = persist.Segments{}

		for service, ref := range services {
			raw, err := readHashed(filepath.Join(data, ref.File), ref.SHA256)
			if err != nil {
				return nil, err
			}

			var seg struct {
				State  json.RawMessage
				Bodies []string
			}

			if err := json.Unmarshal(raw, &seg); err != nil {
				return nil, err
			}

			c.Providers[provider][service] = seg.State
			used[filepath.FromSlash(ref.File)] = true

			for _, digest := range seg.Bodies {
				name := filepath.Join("bodies", "sha256", digest[:2], digest)

				body, err := readHashed(filepath.Join(data, name), digest)
				if err != nil {
					return nil, err
				}

				c.Bodies[digest] = memstore.NewChunk(body)
				used[name] = true
			}
		}
	}

	return c, onlyUsed(data, used)
}

func readHashed(file, want string) ([]byte, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}

	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != want {
		return nil, fmt.Errorf("%w: %s holds other bytes", errState, file)
	}

	return raw, nil
}

func onlyUsed(data string, used map[string]bool) error {
	return filepath.WalkDir(data, func(file string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}

		name, err := filepath.Rel(data, file)
		if err == nil && !used[name] {
			err = fmt.Errorf("%w: the state does not name %s", errState, file)
		}

		return err
	})
}

// WriteState makes c the state of the state file file, which must not exist.
func WriteState(ctx context.Context, file string, c *persist.Capture) error {
	f, err := frozen(ctx, c)
	if err != nil {
		return err
	}

	d, err := persist.OpenStateDir(file)
	if err != nil {
		return err
	}
	defer d.Close()

	_, err = d.Save(ctx, f)

	return err
}
