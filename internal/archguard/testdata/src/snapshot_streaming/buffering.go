package fixture

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"

	"github.com/stackshy/cloudemu/v2/persist"
)

func readBody(r *http.Request) ([]byte, error) {
	return io.ReadAll(r.Body) // want
}

func readBounded(r *http.Request) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r.Body, 1<<20))
}

func readFile(path string) ([]byte, error) {
	return os.ReadFile(path) // want
}

func openFile(path string) (*persist.Capture, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	return persist.ReadBundle(f)
}

func bufferBundle(ctx context.Context, f *persist.Frozen) ([]byte, error) {
	var b bytes.Buffer // want
	err := f.WriteBundle(ctx, &b)

	return b.Bytes(), err
}

func marshalCapture(c *persist.Capture) ([]byte, error) {
	return json.Marshal(c) // want
}

func indent(v any) ([]byte, error) {
	return json.MarshalIndent(v, "", "  ") // want
}

func marshalAnswer(v map[string]string) ([]byte, error) {
	var b bytes.Buffer
	err := json.NewEncoder(&b).Encode(v)

	return b.Bytes(), err
}
