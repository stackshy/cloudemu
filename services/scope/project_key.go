package scope

import "strings"

// Key joins a project and a project-local name into the one key shape used by
// project-scoped stores.
func Key(project, local string) string {
	return project + "/" + local
}

// Split is the inverse of Key. ok is false for a key with no project part.
func Split(key string) (project, local string, ok bool) {
	i := strings.IndexByte(key, '/')
	if i < 0 {
		return "", key, false
	}

	return key[:i], key[i+1:], true
}

// FromPath returns the project of the first "projects/{p}" pair in a URL, a
// URL path or a resource name, or "" when there is none.
func FromPath(p string) string {
	parts := strings.Split(p, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "projects" && parts[i+1] != "" {
			return parts[i+1]
		}
	}

	return ""
}
