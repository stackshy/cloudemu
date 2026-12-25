// Package marked keeps its whole Mock off the chain, and says why.
package marked

// Mock stores keys.
//
//cloudemu:nointercept no driver takes a context yet
type Mock struct{}

func (m *Mock) GetKey(name string) (string, error) { return "", nil }
