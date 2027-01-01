package spanner

// SetProjectNumberResolver lets the config, database or backup a request refers to name its
// project by number. The factory calls it once, before the provider is used.
func (m *Mock) SetProjectNumberResolver(fn func(number string) (string, bool)) { m.projectID = fn }
