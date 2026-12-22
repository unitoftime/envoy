package net

import (
	"context"
	"net"
)

type TcpDialer struct {
	Url string
	// TlsConfig *tls.Config
}
func (d TcpDialer) DialPipe(ctx context.Context) (Pipe, error) {
	_, host := parseSchemeHost(d.Url)
	return dialTcp(ctx, host)
}

func newTcpPipe(conn net.Conn) Pipe {
	return newFramedPipe(queueWrites(conn, false), "tcp")
}

func dialTcp(ctx context.Context, host string) (Pipe, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}

	return newTcpPipe(conn), nil
}

type TcpListener struct {
	listener net.Listener
}
func newTcpListener(c *ListenConfig) (*TcpListener, error) {
	listener, err := net.Listen(c.scheme, c.host)
	if err != nil {
		return nil, err
	}
	sockListener := &TcpListener{
		listener: listener,
	}
	return sockListener, nil
}

func (l *TcpListener) Accept() (Socket, error) {
	c, err := l.listener.Accept()
	if err != nil {
		return nil, err
	}

	return newAcceptedSocket(newTcpPipe(c)), nil
}
func (l *TcpListener) Close() error {
	return l.listener.Close()
}
func (l *TcpListener) Addr() net.Addr {
	return l.listener.Addr()
}

