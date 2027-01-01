package cloudtasks

// SetProjectNumberResolver lets the name of a queue or task name its
// project by number. The factory calls it once, before the provider is used.
func (m *Mock) SetProjectNumberResolver(fn func(number string) (string, bool)) { m.projectID = fn }
