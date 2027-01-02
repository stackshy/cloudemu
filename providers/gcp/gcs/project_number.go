package gcs

import "cmp"

// fallbackProjectNumber stands in when the project of a bucket has no number:
// a backend used on its own, or a project the resource manager does not know.
const fallbackProjectNumber = "123456789012"

// SetProjectNumbers wires the lookup of a project's number, which buckets and
// their projectTeam ACL entries report.
func (m *Mock) SetProjectNumbers(fn func(project string) string) {
	m.projectNumbers = fn
}

func (m *Mock) projectNumber(project string) string {
	if m.projectNumbers == nil {
		return fallbackProjectNumber
	}

	return cmp.Or(m.projectNumbers(project), fallbackProjectNumber)
}
