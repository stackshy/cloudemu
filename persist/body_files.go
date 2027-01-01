package persist

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"

	"github.com/stackshy/cloudemu/v2/internal/atomicfile"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// bodiesDir holds one file per body chunk, named by its digest. A file is
// written once and never changes.
const bodiesDir = "bodies/sha256"

// bodyFan is how many digits of the digest name the directory of a body file.
const bodyFan = 2

func bodyFile(digest string) string { return path.Join(bodiesDir, digest[:bodyFan], digest) }

// isDigest reports whether s is a hex SHA-256, so it can be part of a path.
func isDigest(s string) bool {
	b, err := hex.DecodeString(s)

	return err == nil && len(b) == sha256.Size && hex.EncodeToString(b) == s
}

func writeBody(dir, digest string, c *memstore.Chunk) error {
	return atomicfile.WriteLater(filepath.Join(dir, filepath.FromSlash(bodyFile(digest))), func(w io.Writer) error {
		_, err := c.WriteTo(w)

		return err
	})
}

func readBody(dir, digest string) (*memstore.Chunk, error) {
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(bodyFile(digest))))
	if err != nil {
		return nil, err
	}

	c := memstore.NewChunk(raw)
	if c.Digest() != digest {
		return nil, fmt.Errorf("%w: %s holds other bytes", ErrDamaged, bodyFile(digest))
	}

	return c, nil
}
