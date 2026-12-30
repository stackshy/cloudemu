package ecr

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// ecrSnapshot is the full serialized state of the ECR mock. The repos store
// holds an unexported *repoData whose nested images store (unexported *imageData)
// and unexported scalar settings must be captured, so it is promoted to an
// exported snapshot form keyed by repository name. The scans store holds a
// fully-exported *driver.ScanResult and round-trips through the generic memstore
// helper. The mutex and the wired deps (opts, monitoring) are not serialized.
type ecrSnapshot struct {
	Repos map[string]*repoSnapshot `json:"repos,omitempty"`
	// Registry-level (not per-repository) state.
	RegistryPolicy  string                                        `json:"registryPolicy,omitempty"`
	Replication     *driver.ReplicationConfiguration              `json:"replication,omitempty"`
	PullThrough     map[string]*driver.PullThroughCacheRule       `json:"pullThrough,omitempty"`
	RegistryScan    *driver.RegistryScanningConfiguration         `json:"registryScan,omitempty"`
	AccountSettings map[string]string                             `json:"accountSettings,omitempty"`
	Templates       map[string]*driver.RepositoryCreationTemplate `json:"templates,omitempty"`
	Previews        map[string]*previewSnapshot                   `json:"previews,omitempty"`
	PresignKey      []byte                                        `json:"presignKey,omitempty"`
	// Uploads are the open layer uploads by upload id.
	Uploads map[string]*uploadSnapshot `json:"uploads,omitempty"`
	// Tokens are the authorization tokens in force, by the hash of their password.
	Tokens map[string]registryToken `json:"tokens,omitempty"`
}

// uploadSnapshot is an open layer upload. An upload saved without bodies comes
// back with no bytes, so its client sends the layer again from the start.
type uploadSnapshot struct {
	Repository string            `json:"repository"`
	Body       *snapshot.BodyRef `json:"body"`
	StartedAt  time.Time         `json:"startedAt"`
}

// previewSnapshot is the exported form of a repository's latest lifecycle
// policy preview. Its settle window is not persisted: a restored preview reads
// as COMPLETE.
type previewSnapshot struct {
	Text    string                          `json:"text"`
	Results []driver.LifecyclePreviewResult `json:"results,omitempty"`
}

// repoSnapshot mirrors repoData, promoting its unexported settings and nested
// stores. Images carries an exported form because imageData is unexported;
// scans round-trips through the generic helper.
type repoSnapshot struct {
	Info   driver.Repository         `json:"info"`
	Images map[string]*imageSnapshot `json:"images,omitempty"`
	// Blobs are the registry v2 layers, keyed by layer digest. They are
	// captured only when the snapshot includes bodies: a layer without its
	// bytes would not match its digest.
	Blobs         map[string]*snapshot.BodyRef `json:"blobs,omitempty"`
	Scans         memstore.Frozen              `json:"scans,omitzero"`
	Policy        *driver.LifecyclePolicy      `json:"policy,omitempty"`
	RepoPolicy    string                       `json:"repoPolicy,omitempty"`
	ScanOnPush    bool                         `json:"scanOnPush,omitempty"`
	TagMutability string                       `json:"tagMutability,omitempty"`
}

// imageSnapshot mirrors imageData (whose fields are exported but whose type is
// unexported, so json.Marshal cannot reach it through the store).
type imageSnapshot struct {
	Detail driver.ImageDetail `json:"detail"`
	Layers []driver.LayerInfo `json:"layers,omitempty"`
}

// Snapshot captures every repository's state. Layer bytes pushed
// through the registry v2 API are included only when IncludeBodies is set;
// without them a restored image keeps its manifest but its layers must be
// pushed again before it can be pulled.
func (m *Mock) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	// Snapshots run periodically under --persist; dropping expired upload
	// sessions here keeps abandoned upload buffers from living forever.
	m.purgeExpiredUploads()

	m.mu.Lock()
	defer m.mu.Unlock()

	snap := ecrSnapshot{
		RegistryPolicy: m.registryPolicy,
		Replication:    m.replication,
		RegistryScan:   m.registryScan,
		PresignKey:     append([]byte(nil), m.presignKey...),
	}

	if len(m.pullThrough) > 0 {
		snap.PullThrough = m.pullThrough
	}

	if len(m.accountSettings) > 0 {
		snap.AccountSettings = m.accountSettings
	}

	if len(m.templates) > 0 {
		snap.Templates = m.templates
	}

	if len(m.previews) > 0 {
		snap.Previews = make(map[string]*previewSnapshot, len(m.previews))
		for repo, p := range m.previews {
			snap.Previews[repo] = &previewSnapshot{Text: p.text, Results: p.results}
		}
	}

	snap.Repos = m.snapshotRepos()

	// The state is encoded after mu is released, so it must not share the maps
	// writers edit in place.
	snap, _ = memstore.CloneTree(snap).(ecrSnapshot)
	bodies := &snapshot.Bodies{Options: o}

	for name, rs := range snap.Repos {
		if rd, ok := m.repos.Get(name); ok {
			rs.Blobs = snapshotBlobs(rd, bodies)
		}
	}

	snap.Uploads = m.snapshotUploads(bodies)

	if m.tokens.Len() > 0 {
		snap.Tokens = m.tokens.All()
	}

	return bodies.Frozen(snap), nil
}

// snapshotRepos captures every repository without its layer bytes.
func (m *Mock) snapshotRepos() map[string]*repoSnapshot {
	out := make(map[string]*repoSnapshot, m.repos.Len())

	for name, rd := range m.repos.All() {
		out[name] = snapshotRepo(rd)
	}

	return out
}

func snapshotBlobs(rd *repoData, bodies *snapshot.Bodies) map[string]*snapshot.BodyRef {
	out := make(map[string]*snapshot.BodyRef, rd.blobs.Len())

	for digest, body := range rd.blobs.All() {
		if ref := bodies.Kept(body); ref != nil {
			out[digest] = ref
		}
	}

	return out
}

func (m *Mock) snapshotUploads(bodies *snapshot.Bodies) map[string]*uploadSnapshot {
	if m.uploads.Len() == 0 {
		return nil
	}

	out := make(map[string]*uploadSnapshot, m.uploads.Len())
	for id, s := range m.uploads.All() {
		out[id] = &uploadSnapshot{Repository: s.repository, Body: bodies.Ref(memstore.NewBody(s.buf)), StartedAt: s.startedAt}
	}

	return out
}

// restoreUploads reopens the saved uploads in the restored repositories.
func (m *Mock) restoreUploads(seg snapshot.Segment, saved map[string]*uploadSnapshot) error {
	for id, us := range saved {
		rd, ok := m.repos.Get(us.Repository)
		if !ok {
			continue
		}

		body, _, err := seg.Body(*us.Body)
		if err != nil {
			return fmt.Errorf("ecr: restore layer upload %s: %w", id, err)
		}

		m.uploads.Set(id, &uploadSession{repository: us.Repository, blobs: rd.blobs, buf: body.Bytes(), startedAt: us.StartedAt})
	}

	return nil
}

func snapshotRepo(rd *repoData) *repoSnapshot {
	rs := &repoSnapshot{
		Info: rd.info, Policy: rd.policy, RepoPolicy: rd.repoPolicy,
		ScanOnPush: rd.scanOnPush, TagMutability: rd.tagMutability, Scans: rd.scans.Freeze(),
	}

	if rd.images.Len() > 0 {
		rs.Images = make(map[string]*imageSnapshot, rd.images.Len())

		for key, img := range rd.images.All() {
			rs.Images[key] = &imageSnapshot{Detail: img.detail, Layers: img.layers}
		}
	}

	return rs
}

// Restore rebuilds every repository under its original name with its images,
// scans, lifecycle/repository policies, and settings intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap ecrSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("ecr: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// A session opened before the restore would complete into restored state.
	m.dropUploads("")

	for name, rs := range snap.Repos {
		rd, err := restoreRepo(seg, rs)
		if err != nil {
			return err
		}

		m.repos.Set(name, rd)
	}

	if err := m.restoreUploads(seg, snap.Uploads); err != nil {
		return err
	}

	m.tokens.Clear()

	for key, t := range snap.Tokens {
		m.tokens.Set(key, t)
	}

	m.registryPolicy = snap.RegistryPolicy
	m.replication = snap.Replication
	m.registryScan = snap.RegistryScan

	if snap.PullThrough != nil {
		m.pullThrough = snap.PullThrough
	}

	if snap.AccountSettings != nil {
		m.accountSettings = snap.AccountSettings
	}

	// Templates and previews belong wholly to the snapshot: a restore replaces
	// them, it does not merge into what is already there.
	m.templates = snap.Templates
	if m.templates == nil {
		m.templates = make(map[string]*driver.RepositoryCreationTemplate)
	}

	m.previews = make(map[string]*lifecyclePreview, len(snap.Previews))
	for repo, p := range snap.Previews {
		m.previews[repo] = &lifecyclePreview{text: p.Text, results: p.Results}
	}

	m.previewWindows = settle.NewSet()
	m.scanWindows = settle.NewSet()

	if len(snap.PresignKey) > 0 {
		m.presignKey = append([]byte(nil), snap.PresignKey...)
	}

	return nil
}

func restoreRepo(seg snapshot.Segment, rs *repoSnapshot) (*repoData, error) {
	rd := &repoData{
		info:          rs.Info,
		images:        memstore.New[*imageData](),
		blobs:         newBlobStore(),
		scans:         memstore.New[*driver.ScanResult](),
		policy:        rs.Policy,
		repoPolicy:    rs.RepoPolicy,
		scanOnPush:    rs.ScanOnPush,
		tagMutability: rs.TagMutability,
	}

	// A repository saved before the type was stored has the default one.
	rd.info.EncryptionType = cmp.Or(rd.info.EncryptionType, encryptionAES256)

	if err := rd.scans.Thaw(rs.Scans); err != nil {
		return nil, fmt.Errorf("ecr: restore scans: %w", err)
	}

	for key, is := range rs.Images {
		rd.images.Set(key, &imageData{detail: is.Detail, layers: is.Layers})
	}

	for digest, ref := range rs.Blobs {
		body, _, err := seg.Body(*ref)
		if err != nil {
			return nil, fmt.Errorf("ecr: restore layer %s: %w", digest, err)
		}

		rd.blobs.Set(digest, body)
	}

	return rd, nil
}
