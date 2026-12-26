package wirestate

import "github.com/stackshy/cloudemu/v2/providers/azure/handlerstate"

type drivers struct{ HandlerState *handlerstate.Mock }

type pubsub interface{ AttachWireState(any) error }

type firestore interface{ RegisterAdminState(any) }

func build(d drivers, ps pubsub, fs firestore, h handlerstate.Persister) { // want
	persistHandlerState(d.HandlerState, "azure/fixture", h) // want
	_ = ps.AttachWireState(h)                               // want
	fs.RegisterAdminState(h)                                // want
}

func persistHandlerState(store *handlerstate.Mock, name string, h handlerstate.Persister) { // want
	_ = store.Register(name, h)
}

// A method of the same name is a declaration, not a registration.
func (d drivers) AttachWireState(any) error { return nil }
