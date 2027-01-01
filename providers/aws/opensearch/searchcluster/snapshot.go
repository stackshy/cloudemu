package searchcluster

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/internal/searchengine"
)

// clusterSnapshot is the serialized state of a Cluster. The compiled schemas
// and the indexed fields are rebuilt on restore.
type clusterSnapshot struct {
	UUID    string           `json:"uuid"`
	Indexes []*indexSnapshot `json:"indexes,omitempty"`
}

type indexSnapshot struct {
	Name      string                       `json:"name"`
	UUID      string                       `json:"uuid"`
	Created   time.Time                    `json:"created"`
	CreatedBy int                          `json:"createdBy"`
	Settings  map[string]any               `json:"settings,omitempty"`
	Mapping   map[string]any               `json:"mapping,omitempty"`
	NextSeq   int64                        `json:"nextSeq"`
	RemapSeq  int64                        `json:"remapSeq,omitempty"`
	Docs      []docSnapshot                `json:"docs,omitempty"`
	Deleted   map[string]tombstoneSnapshot `json:"deleted,omitempty"`
	SweepAt   int                          `json:"sweepAt,omitempty"`
}

type docSnapshot struct {
	ID      string          `json:"id"`
	Version int64           `json:"version"`
	Seq     int64           `json:"seq"`
	Source  json.RawMessage `json:"source,omitempty"`
	// SourceText holds the source instead of Source when encoding it as raw
	// JSON would rewrite its bytes: json.Marshal escapes "<", ">" and "&".
	SourceText string `json:"sourceText,omitempty"`
	// Fields names the indexed fields of a document older than the last mapping
	// change, which may hold values the present mapping would index.
	Fields []string `json:"fields,omitempty"`
	// Indexed holds what those fields have in the index.
	searchengine.Indexed
}

type tombstoneSnapshot struct {
	Version int64     `json:"version"`
	At      time.Time `json:"at"`
}

// Snapshot serializes the cluster: every index with its documents, versions
// and sequence numbers.
func (c *Cluster) Snapshot() (json.RawMessage, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	out := clusterSnapshot{UUID: c.uuid}

	for _, name := range slices.Sorted(maps.Keys(c.indexes)) {
		out.Indexes = append(out.Indexes, c.indexes[name].snapshot())
	}

	return json.Marshal(out)
}

func (x *index) snapshot() *indexSnapshot {
	s := &indexSnapshot{
		Name: x.Name, UUID: x.UUID, Created: x.created, CreatedBy: x.createdBy,
		Settings: x.Settings, Mapping: x.Mapping, NextSeq: x.nextSeq, RemapSeq: x.remapSeq,
		Deleted: make(map[string]tombstoneSnapshot, len(x.deleted)), SweepAt: x.sweepAt,
	}

	for _, id := range slices.Sorted(maps.Keys(x.Docs)) {
		d := x.Docs[id]
		ds := docSnapshot{ID: d.ID, Version: d.Version, Seq: d.Seq}
		ds.setSource(d.Source)

		if d.Seq < x.remapSeq {
			ds.Fields, ds.Indexed = d.Fields.Names(), x.Index.Indexed(d.Fields)
		}

		s.Docs = append(s.Docs, ds)
	}

	for id, t := range x.deleted {
		s.Deleted[id] = tombstoneSnapshot{Version: t.version, At: t.at}
	}

	return s
}

func (ds *docSnapshot) setSource(source json.RawMessage) {
	const escaped = "<>&\u2028\u2029"

	if bytes.ContainsAny(source, escaped) && utf8.Valid(source) {
		ds.SourceText = string(source)
	} else {
		ds.Source = source
	}
}

func (ds *docSnapshot) source() json.RawMessage {
	if ds.SourceText != "" {
		return json.RawMessage(ds.SourceText)
	}

	return ds.Source
}

// errNullIndex reports a snapshot that was edited by hand.
var errNullIndex = errors.New("searchcluster: parse snapshot: an index is null")

// Restore replaces the cluster's state with a snapshot.
func (c *Cluster) Restore(raw json.RawMessage) error {
	v, err := searchengine.Decode(raw)
	if err != nil {
		return fmt.Errorf("searchcluster: parse snapshot: %w", err)
	}

	var snap clusterSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return fmt.Errorf("searchcluster: parse snapshot: %w", err)
	}

	// The generic decode keeps mapping numbers exact.
	generic, _ := v.(map[string]any)
	list, _ := generic["indexes"].([]any)

	indexes := make(map[string]*index, len(snap.Indexes))

	for i, s := range snap.Indexes {
		if s == nil {
			return errNullIndex
		}

		g, _ := list[i].(map[string]any)
		s.Mapping, _ = g["mapping"].(map[string]any)

		x, err := s.restore()
		if err != nil {
			return fmt.Errorf("searchcluster: restore index %s: %w", s.Name, err)
		}

		indexes[s.Name] = x
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.uuid, c.indexes = snap.UUID, indexes

	return nil
}

func (s *indexSnapshot) restore() (*index, error) {
	x := &index{
		Index: searchengine.Index{
			Name: s.Name, UUID: s.UUID, Settings: s.Settings, Mapping: s.Mapping,
			Docs: make(map[string]*searchengine.Document, len(s.Docs)),
		},
		created: s.Created, createdBy: s.CreatedBy, nextSeq: s.NextSeq, remapSeq: s.RemapSeq,
		deleted: make(map[string]tombstone, len(s.Deleted)), sweepAt: s.SweepAt,
	}

	if x.Settings == nil {
		x.Settings = map[string]any{}
	}

	if x.Mapping == nil {
		x.Mapping = map[string]any{}
	}

	err := x.CheckSettings()
	if err != nil {
		return nil, err
	}

	if x.Schema, err = x.LoadMapping(x.Mapping); err != nil {
		return nil, err
	}

	for i := range s.Docs {
		d, err := x.restoreDocument(&s.Docs[i])
		if err != nil {
			return nil, err
		}

		x.Docs[d.ID] = d
	}

	for id, t := range s.Deleted {
		x.deleted[id] = tombstone{version: t.Version, at: t.At}
	}

	return x, nil
}

func (x *index) restoreDocument(d *docSnapshot) (*searchengine.Document, error) {
	source := d.source()

	src, err := searchengine.ParseSource(source)
	if err != nil {
		return nil, err
	}

	data, err := x.Reindex(d.ID, src)
	if err != nil {
		return nil, err
	}

	if d.Seq < x.remapSeq {
		data.Keep(d.Fields)

		if err := x.SetIndexed(data, d.Indexed); err != nil {
			return nil, err
		}
	}

	return &searchengine.Document{
		ID: d.ID, Source: searchengine.CompactSource(source), Version: d.Version, Seq: d.Seq, Fields: data,
	}, nil
}
