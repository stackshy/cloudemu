package spanner

import (
	"regexp"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Id forms from the REST reference for instances.create and databases.create.
var (
	instanceIDPattern = regexp.MustCompile(`^[a-z][-a-z0-9]{0,62}[a-z0-9]$`)
	databaseIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,28}[a-z0-9]$`)
)

const (
	minDisplayName = 4
	maxDisplayName = 30
)

func checkDatabaseID(name string) error {
	if id := lastSegment(name); !databaseIDPattern.MatchString(id) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"invalid database id %q: it must be 2 to 30 characters matching [a-z][a-z0-9_-]*[a-z0-9]", id)
	}

	return nil
}

// checkInstanceName validates the instance id and the config it names, which
// must be a configuration of the same project.
func checkInstanceName(name, config string) error {
	project, id, _ := strings.Cut(strings.TrimPrefix(name, "projects/"), "/instances/")
	if !instanceIDPattern.MatchString(id) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"invalid instance id %q: it must be 2 to 64 characters matching [a-z][-a-z0-9]*[a-z0-9]", id)
	}

	if !strings.HasPrefix(config, "projects/"+project+"/instanceConfigs/") {
		return cerrors.Newf(cerrors.InvalidArgument,
			"instance config %q must be of the form projects/%s/instanceConfigs/{config}", config, project)
	}

	for _, c := range instanceConfigs(project) {
		if c.Name == config {
			return nil
		}
	}

	return notFound("instance config", config)
}

// checkDisplayName enforces the documented length and per-project uniqueness of
// an instance display name. The caller holds the lock.
func (m *Mock) checkDisplayName(instance, displayName string) error {
	if n := utf8.RuneCountInString(displayName); n < minDisplayName || n > maxDisplayName {
		return cerrors.Newf(cerrors.InvalidArgument,
			"display_name %q must be between %d and %d characters", displayName, minDisplayName, maxDisplayName)
	}

	project, _, _ := strings.Cut(instance, "/instances/")

	for _, k := range m.instances.Keys() {
		other, ok := m.instances.Get(k)
		if ok && k != instance && other.DisplayName == displayName && strings.HasPrefix(k, project+"/instances/") {
			return cerrors.Newf(cerrors.InvalidArgument, "display_name %q is already used by %q", displayName, k)
		}
	}

	return nil
}
