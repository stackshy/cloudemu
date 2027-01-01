package wirestate

import "github.com/stackshy/cloudemu/v2/internal/snapshot"

type store interface {
	Register(name string, h snapshot.Persister) error
}

type drivers struct{ HandlerState store }

type pubsub interface{ AttachWireState(any) error }

type firestore interface{ RegisterAdminState(any) }

func build(d drivers, ps pubsub, fs firestore, h snapshot.Persister) { // want
	persistHandlerState(d.HandlerState, "azure/fixture", h) // want
	_ = ps.AttachWireState(h)                               // want
	fs.RegisterAdminState(h)                                // want
}

func persistHandlerState(store store, name string, h snapshot.Persister) { // want
	_ = store.Register(name, h)
}

// A method of the same name is a declaration, not a registration.
func (d drivers) AttachWireState(any) error { return nil }
