package persist

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"

	"github.com/stackshy/cloudemu/v2/internal/atomicfile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// segment is the state of one service in a bundle, and in a file of its own in
// a state directory.
type segment struct {
	State  json.RawMessage `json:"state"`
	Bodies []string        `json:"bodies,omitempty"`
}

const (
	segmentsDir = "segments"
	// segmentHash is how much of the sha256 is in the name of a segment file.
	segmentHash = 16
)

// segmentRef names a segment file in the manifest.
type segmentRef struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// segmentFile returns the path of a segment in the data directory. It holds
// the hash of the content, so another content is another file.
func segmentFile(provider, service, sum string) string {
	return path.Join(segmentsDir, provider, service+"."+sum[:segmentHash]+".json")
}

// encodedSegment is what a segment file holds, in parts, so the state of a
// large service is not copied.
type encodedSegment [][]byte

func encodeSegment(seg snapshot.Segment) (encodedSegment, error) {
	tail := []byte("}")

	if len(seg.Digests) > 0 {
		digests, err := json.Marshal(seg.Digests)
		if err != nil {
			return nil, err
		}

		tail = fmt.Appendf(nil, `,"bodies":%s}`, digests)
	}

	return encodedSegment{[]byte(`{"state":`), seg.State, tail}, nil
}

func (e encodedSegment) ref(provider, service string) segmentRef {
	sum, size := sha256.New(), int64(0)

	for _, part := range e {
		_, _ = sum.Write(part)
		size += int64(len(part))
	}

	hash := hex.EncodeToString(sum.Sum(nil))

	return segmentRef{File: segmentFile(provider, service, hash), SHA256: hash, Size: size}
}

func (e encodedSegment) write(file string) error {
	return atomicfile.WriteLater(file, func(w io.Writer) error {
		for _, part := range e {
			if _, err := w.Write(part); err != nil {
				return err
			}
		}

		return nil
	})
}

// readSegment returns the segment ref names in the data directory dir.
func readSegment(dir string, ref segmentRef) (segment, error) {
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(ref.File)))
	if err != nil {
		return segment{}, err
	}

	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != ref.SHA256 {
		return segment{}, fmt.Errorf("%w: %s holds other bytes", ErrDamaged, ref.File)
	}

	var seg segment
	if err := json.Unmarshal(raw, &seg); err != nil {
		return segment{}, fmt.Errorf("%w: %s: %w", ErrDamaged, ref.File, err)
	}

	return seg, nil
}
