package searchengine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"
	"unicode/utf8"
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
		Name: x.name, UUID: x.uuid, Created: x.created, CreatedBy: x.createdBy,
		Settings: x.settings, Mapping: x.mapping, NextSeq: x.nextSeq, RemapSeq: x.remapSeq,
		Deleted: make(map[string]tombstoneSnapshot, len(x.deleted)),
	}

	for _, id := range slices.Sorted(maps.Keys(x.docs)) {
		d := x.docs[id]
		ds := docSnapshot{ID: id, Version: d.version, Seq: d.seq}
		ds.setSource(d.source)

		if d.seq < x.remapSeq {
			ds.Fields = slices.Sorted(maps.Keys(d.data))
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

// Restore replaces the cluster's state with a snapshot.
func (c *Cluster) Restore(raw json.RawMessage) error {
	v, err := decode(raw)
	if err != nil {
		return fmt.Errorf("searchengine: parse snapshot: %w", err)
	}

	var snap clusterSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return fmt.Errorf("searchengine: parse snapshot: %w", err)
	}

	// The generic decode keeps mapping numbers exact.
	generic, _ := v.(map[string]any)
	list, _ := generic["indexes"].([]any)

	indexes := make(map[string]*index, len(snap.Indexes))

	for i, s := range snap.Indexes {
		g, _ := list[i].(map[string]any)
		s.Mapping, _ = g["mapping"].(map[string]any)

		x, err := s.restore()
		if err != nil {
			return fmt.Errorf("searchengine: restore index %s: %w", s.Name, err)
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
		name: s.Name, uuid: s.UUID, created: s.Created, createdBy: s.CreatedBy, nextSeq: s.NextSeq,
		remapSeq: s.RemapSeq,
		settings: map[string]any{}, mapping: s.Mapping,
		docs: make(map[string]*document, len(s.Docs)), deleted: make(map[string]tombstone, len(s.Deleted)),
	}

	if x.mapping == nil {
		x.mapping = map[string]any{}
	}

	flattenInto(x.settings, "", s.Settings)

	err := x.readShardSettings()
	if err != nil {
		return nil, err
	}

	if x.schema, err = x.compileMapping(x.mapping); err != nil {
		return nil, err
	}

	for _, d := range s.Docs {
		source := d.source()

		src, err := parseSource(source)
		if err != nil {
			return nil, err
		}

		data, err := x.reindex(d.ID, src)
		if err != nil {
			return nil, err
		}

		if d.Seq < s.RemapSeq {
			maps.DeleteFunc(data, func(name string, _ *fieldData) bool { return !slices.Contains(d.Fields, name) })
		}

		x.docs[d.ID] = &document{id: d.ID, source: compactSource(source), version: d.Version, seq: d.Seq, data: data}
	}

	for id, t := range s.Deleted {
		x.deleted[id] = tombstone{version: t.Version, at: t.At}
	}

	return x, nil
}
