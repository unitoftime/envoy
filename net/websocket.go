package net

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/coder/websocket"
)

// Note: The conn has to come from websocket.NetConn, where every write is one message
func newWsPipe(conn net.Conn) Pipe {
	return messagePipe{queueWrites(conn, true), "wss"}
}

// Note: The context has to be background because the connection outlives its dial or request
func wsNetConn(wsConn *websocket.Conn) net.Conn {
	return websocket.NetConn(context.Background(), wsConn, websocket.MessageBinary)
}

type WebsocketDialer struct {
	Url string
	TlsConfig *tls.Config
}
func (d WebsocketDialer) DialPipe(ctx context.Context) (Pipe, error) {
	conn, err := dialWs(ctx, d.Url, d.TlsConfig)
	if err != nil {
		return nil, err
	}

	return newWsPipe(wsNetConn(conn)), nil
}

// --------------------------------------------------------------------------------
// - Listener
// --------------------------------------------------------------------------------
type WebsocketListener struct {
	acceptQueue
	httpServer *http.Server
	originPatterns []string
	addr net.Addr
}
func newWebsocketListener(c *ListenConfig) (*WebsocketListener, error) {
	// TODO - Is tcp always correct here?
	listener, err := tls.Listen("tcp", c.host, c.TlsConfig)
	if err != nil {
		return nil, err
	}

	httpServer := c.HttpServer
	if httpServer == nil {
		httpServer = &http.Server{
			ReadTimeout: 10 * time.Second,
			WriteTimeout: 10 * time.Second,
		}
	}

	wsl := &WebsocketListener{
		acceptQueue: newAcceptQueue(),
		httpServer: httpServer,
		originPatterns: c.OriginPatterns,
		addr: listener.Addr(),
	}
	httpServer.Handler = wsl

	go func() {
		// Serve only returns once the listener can't be served anymore, so surface the reason through Accept
		// Note: If we were closed then Accept already has its reason, and this does nothing
		wsl.cancel(httpServer.Serve(listener))
	}()

	return wsl, nil
}

// The accepted websocket, with the addresses of the request that opened it. On its own it only reports placeholders
type requestConn struct {
	net.Conn
	localAddr, remoteAddr net.Addr
}
func (c requestConn) LocalAddr() net.Addr {
	return c.localAddr
}
func (c requestConn) RemoteAddr() net.Addr {
	return c.remoteAddr
}

// Every connection is set up inside its own request handler. Failures only affect that connection, so they are logged rather than returned from Accept
func (l *WebsocketListener) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: l.originPatterns,
	})
	if err != nil {
		// Note: Accept already wrote the http error response. These are routine from scanners and bad origins
		logger.Debug().
			Err(err).
			Str("remote", r.RemoteAddr).
			Msg("envoy: websocket upgrade failed")
		return
	}

	l.push(newWsPipe(requestConn{wsNetConn(conn), l.addr, textAddr{"tcp", r.RemoteAddr}}))
}

// Note: Connections that were already accepted stay open
func (l *WebsocketListener) Close() error {
	l.cancel(net.ErrClosed)

	ctx, cancel := context.WithTimeout(context.Background(), 10 * time.Second)
	defer cancel()
	err := l.httpServer.Shutdown(ctx)
	if err != nil {
		return errors.Join(err, l.httpServer.Close())
	}
	return nil
}
func (l *WebsocketListener) Addr() net.Addr {
	return l.addr
}
