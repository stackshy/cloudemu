// Package subclient returns a client whose calls the chain cannot see.
package subclient

import "context"

type Mock struct{}

// Workspace holds a Client in a named field: its own method set has no
// ctx-first method, so returning it is fine.
type Workspace struct{ inner *Client }

type Client struct{}

func (c *Client) Put(ctx context.Context, key string) error { return nil }

func (m *Mock) Workspace(ctx context.Context, id string) (*Workspace, error) { return nil, nil }

// embedded has ctx-first methods through its embedded Client.
type embedded struct{ *Client }

func (m *Mock) Embedded(ctx context.Context) (embedded, error) { return embedded{}, nil }
