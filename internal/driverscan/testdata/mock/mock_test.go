package mock

import "context"

//cloudemu:operation lro
func (m *Mock) TestOnly(ctx context.Context) error { return nil }
