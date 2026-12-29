//go:build unix

package servetest

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"time"
)

const dialTimeout = 2 * time.Second

// Listeners returns every listener serve wrote in its endpoints file, keyed by
// cloud. It is the one enumerator of listeners, so a guard that walks it
// covers a listener added later without a change.
func (i *Instance) Listeners() map[Cloud]string {
	return maps.Clone(i.URL)
}

// readEndpoints parses the endpoints file serve writes once every listener is
// bound.
func readEndpoints(path string) (map[Cloud]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var raw map[string]string
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("endpoints file %s: %w", path, err)
	}

	out := make(map[Cloud]string, len(raw))
	for k, v := range raw {
		out[Cloud(k)] = v
	}

	return out, nil
}

// dialAll opens and closes one TCP connection to each listener.
func dialAll(ctx context.Context, urls map[Cloud]string) error {
	d := net.Dialer{Timeout: dialTimeout}

	for c, raw := range urls {
		host := raw
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			host = u.Host
		}

		conn, err := d.DialContext(ctx, "tcp", host)
		if err != nil {
			return fmt.Errorf("%w: %s listener %s: %w", ErrNotReady, c, raw, err)
		}

		_ = conn.Close()
	}

	return nil
}
