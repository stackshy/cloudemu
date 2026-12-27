package secretmanager

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// secretsSnapshot is the full serialized state of the GCP Secret Manager mock:
// every secret keyed by name, each with its metadata and version history, so
// identifiers (self-link, version ids) restore unchanged.
type secretsSnapshot struct {
	Secrets map[string]*secretSnapshot `json:"secrets,omitempty"`
}

type secretSnapshot struct {
	Info       driver.SecretInfo      `json:"info"`
	Versions   []driver.SecretVersion `json:"versions,omitempty"`
	VerCounter int                    `json:"verCounter,omitempty"`
	IAM        *driver.GCPIAMPolicy   `json:"iam,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every secret's full state as JSON. IncludeBodies is unused:
// a secret without its value cannot be restored usefully, so values are always
// captured.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := secretsSnapshot{Secrets: make(map[string]*secretSnapshot)}

	for name, sd := range m.secrets.All() {
		snap.Secrets[name] = &secretSnapshot{
			Info:       sd.info,
			Versions:   sd.versions,
			VerCounter: sd.verCounter,
			IAM:        sd.iam,
		}
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every secret under its original key with its metadata and
// version history intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap secretsSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("secretmanager: parse snapshot: %w", err)
	}

	for key, ss := range snap.Secrets {
		m.secrets.Set(key, &secretData{
			info:       ss.Info,
			versions:   ss.Versions,
			verCounter: ss.VerCounter,
			iam:        ss.IAM,
		})
	}

	return nil
}
