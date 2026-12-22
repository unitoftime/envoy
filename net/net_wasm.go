//go:build js
// +build js

package net

import (
	"context"
	"crypto/tls"

	"github.com/coder/websocket"
)

func dialWs(ctx context.Context, url string, tlsConfig *tls.Config) (*websocket.Conn, error) {
	wsConn, _, err := websocket.Dial(ctx, url, nil)
	return wsConn, err
}

// Note: The browser already queues every write itself, so there is nothing for us to wait on
func queueWrites(conn rawConn, messages bool) rawConn {
	return conn
}
