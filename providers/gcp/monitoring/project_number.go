package monitoring

// SetProjectNumberResolver lets a notification channel or a time series name its
// project by number. The factory calls it once, before the provider is used.
func (m *Mock) SetProjectNumberResolver(fn func(number string) (string, bool)) { m.projectID = fn }
