package server

import "net/http"

// Codec writes the errors of one wire protocol. A route names the codec its
// clients read, so an error raised before the handler runs, such as a missing
// signature, reaches them in the shape of the service they called. The codecs
// live in the server/wire package of each protocol.
type Codec interface {
	// WriteError writes err, a cloudemu error, with the status and code the
	// protocol gives its reason or its code.
	WriteError(w http.ResponseWriter, r *http.Request, err error)
	// WriteNotImplemented answers an operation cloudemu does not have.
	WriteNotImplemented(w http.ResponseWriter, r *http.Request)
}

// PickCodec is the codec of a route whose requests come in more than one
// protocol. It returns the codec of the one r speaks.
type PickCodec func(r *http.Request) Codec

// WriteError writes err in the protocol of r.
func (p PickCodec) WriteError(w http.ResponseWriter, r *http.Request, err error) {
	p(r).WriteError(w, r, err)
}

// WriteNotImplemented answers an operation cloudemu does not have, in the
// protocol of r.
func (p PickCodec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	p(r).WriteNotImplemented(w, r)
}
