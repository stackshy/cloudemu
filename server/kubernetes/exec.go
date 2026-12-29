package kubernetes

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/httpstream/wsstream"
	"k8s.io/apimachinery/pkg/util/remotecommand"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// kindStatus is the kind of an apiserver's answer about a request.
const kindStatus = "Status"

// execStreamIdleTimeout bounds an idle exec or attach session so a stuck
// client can't hold the hijacked connection open forever.
const execStreamIdleTimeout = 30 * time.Second

// subresourceAttach is the Pod subresource that joins the running container.
const subresourceAttach = "attach"

// asksExec reports a request for a Pod's exec or attach streams. Only the
// WebSocket streaming protocol is served: any other client (SPDY-only) sends a
// plain request, which the engine answers with a typed Status rather than a
// hijack panic or a raw 501.
func asksExec(r *http.Request, route *resourceRoute) bool {
	return r.Method != http.MethodDelete && route.APIGroup == "" && route.Resource == "pods" &&
		(route.Subresource == "exec" || route.Subresource == subresourceAttach) && wsstream.IsWebSocketRequest(r)
}

// serveExec runs an exec or attach session over a WebSocket. The engine opens
// the streams once it knows the Pod, so a missing Pod is a plain 404.
func (h *Handler) serveExec(w http.ResponseWriter, r *http.Request, uid string, route *resourceRoute) {
	session := &execSession{}
	defer session.close()

	err := h.api.Exec(r.Context(), uid, k8s.ExecRequest{
		Namespace: route.Namespace,
		Pod:       route.Name,
		Attach:    route.Subresource == subresourceAttach,
		Command:   r.URL.Query()["command"],
	}, func() (k8s.Streams, error) { return session.open(w, r) })

	switch {
	case err == nil:
		session.succeed()
	case !errors.Is(err, errHandshake):
		k8sstatus.WriteError(w, err)
	}
}

// errHandshake reports a failed WebSocket upgrade (e.g. an unsupported
// subprotocol). The WebSocket server already wrote the rejection.
var errHandshake = errors.New("websocket handshake failed")

// execSession is the WebSocket connection of one exec or attach.
type execSession struct {
	conn *wsstream.Conn
	errs io.Writer
}

// open upgrades the connection to its streams.
func (e *execSession) open(w http.ResponseWriter, r *http.Request) (k8s.Streams, error) {
	conn := wsstream.NewConn(execChannelProtocols())
	conn.SetIdleTimeout(execStreamIdleTimeout)

	_, streams, err := conn.Open(w, r)
	if err != nil {
		// The failed conn is dropped, not kept for close: its Close would wait
		// forever for the handshake and leak this goroutine.
		return k8s.Streams{}, errHandshake
	}

	e.conn, e.errs = conn, streams[remotecommand.StreamErr]

	return k8s.Streams{
		Stdin:  streams[remotecommand.StreamStdIn],
		Resize: streams[remotecommand.StreamResize],
		Stdout: streams[remotecommand.StreamStdOut],
		Stderr: streams[remotecommand.StreamStdErr],
	}, nil
}

// succeed writes a Success Status to the error channel, the exit-0 signal
// remotecommand clients wait for, so `kubectl exec` returns 0.
func (e *execSession) succeed() {
	data, err := json.Marshal(&metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: kindStatus, APIVersion: coreVersion},
		Status:   metav1.StatusSuccess,
	})
	if err != nil {
		return
	}

	_, _ = e.errs.Write(data)
}

// close ends the connection, which also ends the engine's reads of stdin and
// resize.
func (e *execSession) close() {
	if e.conn != nil {
		_ = e.conn.Close()
	}
}

// execChannelProtocols builds the remotecommand channel protocol map: stdin=0,
// stdout=1, stderr=2, error=3, resize=4. It adds v4/v5.channel.k8s.io, which
// wsstream.NewDefaultChannelProtocols omits (it registers only ""/channel.k8s.io/
// base64.channel.k8s.io), so kubectl >=1.29 and Helm v4, which negotiate the
// WebSocket v5 CLOSE protocol, are honored.
func execChannelProtocols() map[string]wsstream.ChannelProtocolConfig {
	channels := []wsstream.ChannelType{
		remotecommand.StreamStdIn:  wsstream.ReadChannel,
		remotecommand.StreamStdOut: wsstream.WriteChannel,
		remotecommand.StreamStdErr: wsstream.WriteChannel,
		remotecommand.StreamErr:    wsstream.WriteChannel,
		remotecommand.StreamResize: wsstream.ReadChannel,
	}

	protocols := wsstream.NewDefaultChannelProtocols(channels)
	binary := wsstream.ChannelProtocolConfig{Binary: true, Channels: channels}
	protocols[remotecommand.StreamProtocolV4Name] = binary
	protocols[remotecommand.StreamProtocolV5Name] = binary

	return protocols
}
