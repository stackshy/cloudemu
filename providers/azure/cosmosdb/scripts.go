package cosmosdb

import (
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// ScriptKind names one of the three server-side script families of a
// container.
type ScriptKind string

// Script kinds.
const (
	ScriptStoredProcedure ScriptKind = "sproc"
	ScriptTrigger         ScriptKind = "trigger"
	ScriptUDF             ScriptKind = "udf"
)

// Script is a stored procedure, trigger or user-defined function. The body is
// stored, not executed.
type Script struct {
	ID               string `json:"id"`
	Body             string `json:"body"`
	TriggerType      string `json:"triggerType,omitempty"`
	TriggerOperation string `json:"triggerOperation,omitempty"`
	// Version increases on every write; the wire layer derives _etag from it.
	Version int64 `json:"version"`
	// TS is the Unix time of the last write.
	TS int64 `json:"ts"`
}

// ScriptWrite selects create, replace or create-or-replace semantics.
type ScriptWrite int

// Script write modes.
const (
	ScriptCreate ScriptWrite = iota
	ScriptReplace
	ScriptUpsert
)

func scriptKey(kind ScriptKind, id string) string {
	return string(kind) + "/" + id
}

// validTrigger checks a trigger's type and operation against the values
// Cosmos accepts.
func validTrigger(sc *Script) error {
	switch sc.TriggerType {
	case "Pre", "Post":
	default:
		return cerrors.Newf(cerrors.InvalidArgument,
			"The trigger type '%s' is invalid. Valid values are Pre and Post.", sc.TriggerType)
	}

	switch sc.TriggerOperation {
	case "All", "Create", "Replace", "Delete", "Update":
	default:
		return cerrors.Newf(cerrors.InvalidArgument,
			"The trigger operation '%s' is invalid. Valid values are All, Create, Replace, Delete and Update.",
			sc.TriggerOperation)
	}

	return nil
}

// PutScript writes a script of container table, stamped with the write time.
// It reports whether the script was created.
func (s *Meta) PutScript(table string, kind ScriptKind, sc *Script, mode ScriptWrite) (Script, bool, error) {
	if sc.ID == "" {
		return Script{}, false, missingProperty("id")
	}

	if sc.Body == "" {
		return Script{}, false, missingProperty("body")
	}

	if kind == ScriptTrigger {
		if err := validTrigger(sc); err != nil {
			return Script{}, false, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	set := s.scripts[table]
	if set == nil {
		set = make(map[string]Script)
		s.scripts[table] = set
	}

	key := scriptKey(kind, sc.ID)
	prev, existed := set[key]

	switch {
	case mode == ScriptCreate && existed:
		return Script{}, false, cerrors.New(cerrors.AlreadyExists, "Resource with specified id or name already exists.")
	case mode == ScriptReplace && !existed:
		return Script{}, false, cerrors.New(cerrors.NotFound, "Resource Not Found.")
	}

	stored := *sc
	stored.Version = prev.Version + 1
	stored.TS = s.now().Unix()
	set[key] = stored

	return stored, !existed, nil
}

func missingProperty(name string) error {
	return cerrors.Newf(cerrors.InvalidArgument,
		"The input content is invalid because the required properties - '%s; ' - are missing", name)
}

// GetScript returns one script of container table.
func (s *Meta) GetScript(table string, kind ScriptKind, id string) (Script, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if sc, ok := s.scripts[table][scriptKey(kind, id)]; ok {
		return sc, nil
	}

	return Script{}, cerrors.New(cerrors.NotFound, "Resource Not Found.")
}

// ListScripts returns the scripts of one kind in container table, sorted by id.
func (s *Meta) ListScripts(table string, kind ScriptKind) []Script {
	s.mu.RLock()
	defer s.mu.RUnlock()

	prefix := string(kind) + "/"
	out := make([]Script, 0)

	for k, sc := range s.scripts[table] {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			out = append(out, sc)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out
}

// DeleteScript removes one script of container table.
func (s *Meta) DeleteScript(table string, kind ScriptKind, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := scriptKey(kind, id)
	if _, ok := s.scripts[table][key]; !ok {
		return cerrors.New(cerrors.NotFound, "Resource Not Found.")
	}

	delete(s.scripts[table], key)

	return nil
}
