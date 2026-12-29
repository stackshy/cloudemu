package cosmosdb

import (
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func scriptKey(kind driver.CosmosScriptKind, id string) string {
	return string(kind) + "/" + id
}

// validTrigger checks a trigger's type and operation against the values
// Cosmos accepts.
func validTrigger(sc *driver.CosmosScript) error {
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
func (s *Meta) PutScript(
	table string, kind driver.CosmosScriptKind, sc *driver.CosmosScript, mode driver.CosmosScriptWrite,
) (driver.CosmosScript, bool, error) {
	if sc.ID == "" {
		return driver.CosmosScript{}, false, missingProperty("id")
	}

	if sc.Body == "" {
		return driver.CosmosScript{}, false, missingProperty("body")
	}

	if kind == driver.CosmosScriptTrigger {
		if err := validTrigger(sc); err != nil {
			return driver.CosmosScript{}, false, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	set := s.scripts[table]
	if set == nil {
		set = make(map[string]driver.CosmosScript)
		s.scripts[table] = set
	}

	key := scriptKey(kind, sc.ID)
	prev, existed := set[key]

	switch {
	case mode == driver.CosmosScriptCreate && existed:
		return driver.CosmosScript{}, false, cerrors.New(cerrors.AlreadyExists, "Resource with specified id or name already exists.")
	case mode == driver.CosmosScriptReplace && !existed:
		return driver.CosmosScript{}, false, cerrors.New(cerrors.NotFound, "Resource Not Found.")
	}

	stored := *sc
	stored.Version = prev.Version + 1
	stored.TS = s.now().Unix()
	set[key] = stored

	return stored, !existed, nil
}

// CheckScriptID refuses a replace whose body names another script.
func (*Meta) CheckScriptID(id, urlID string) error {
	if id != urlID {
		return cerrors.New(cerrors.InvalidArgument, "The id in the body must match the id in the request URI.")
	}

	return nil
}

// CheckScriptResource refuses an ARM write without a script or with another id
// than name.
func (*Meta) CheckScriptResource(sc *driver.CosmosScript, name string) error {
	if sc == nil {
		return cerrors.New(cerrors.InvalidArgument, "properties.resource is required")
	}

	if sc.ID != name {
		return cerrors.New(cerrors.InvalidArgument, "properties.resource.id must match the resource name "+name)
	}

	return nil
}

func missingProperty(name string) error {
	return cerrors.Newf(cerrors.InvalidArgument,
		"The input content is invalid because the required properties - '%s; ' - are missing", name)
}

// GetScript returns one script of container table.
func (s *Meta) GetScript(table string, kind driver.CosmosScriptKind, id string) (driver.CosmosScript, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if sc, ok := s.scripts[table][scriptKey(kind, id)]; ok {
		return sc, nil
	}

	return driver.CosmosScript{}, cerrors.New(cerrors.NotFound, "Resource Not Found.")
}

// ListScripts returns the scripts of one kind in container table, sorted by id.
func (s *Meta) ListScripts(table string, kind driver.CosmosScriptKind) []driver.CosmosScript {
	s.mu.RLock()
	defer s.mu.RUnlock()

	prefix := string(kind) + "/"
	out := make([]driver.CosmosScript, 0)

	for k, sc := range s.scripts[table] {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			out = append(out, sc)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out
}

// DeleteScript removes one script of container table.
func (s *Meta) DeleteScript(table string, kind driver.CosmosScriptKind, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := scriptKey(kind, id)
	if _, ok := s.scripts[table][key]; !ok {
		return cerrors.New(cerrors.NotFound, "Resource Not Found.")
	}

	delete(s.scripts[table], key)

	return nil
}
