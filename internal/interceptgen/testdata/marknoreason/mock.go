// Package marknoreason does not say why its Mock is off the chain.
package marknoreason

//cloudemu:nointercept
type Mock struct{}

func (m *Mock) GetKey(name string) (string, error) { return "", nil }
