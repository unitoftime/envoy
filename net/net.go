package net

import (
	"context"
	"errors"
	"fmt"
	"time"

	"crypto/tls"
	"net"
	"net/http"
	"net/url"
)

var ErrNetwork = errors.New("network error")
var ErrDisconnected = errors.New("socket disconnected")
var ErrClosed = errors.New("socket closed") // Indicates that the socket is closed. Currently if you get this error then it means the socket will never receive or send again!

type Listener interface {
	// Accept waits for and returns the next connection to the listener.
	Accept() (Socket, error)

	// Close closes the listener.
	// Any blocked Accept operations will be unblocked and return errors.
	Close() error

	// Addr returns the listener's network address.
	Addr() net.Addr
}

// TODO: This is basically a net.Conn
type Pipe interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Close() error

	// LocalAddr returns the local network address, if known.
	LocalAddr() net.Addr

	// RemoteAddr returns the remote network address, if known.
	RemoteAddr() net.Addr

	// SetReadTimeout(time.Duration)
	// SetWriteTimeout(time.Duration)
	Transport() string
}

// The connection underneath a pipe. This is the part of net.Conn that every transport can provide
type rawConn interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Close() error
	LocalAddr() net.Addr
	RemoteAddr() net.Addr
}

// A connection that already carries messages, as opposed to a stream of bytes. See newFramedPipe for those
type messagePipe struct {
	rawConn
	transport string
}
func (p messagePipe) Transport() string {
	return p.transport
}

// An address that we only know as text
type textAddr struct {
	network, address string
}
func (a textAddr) Network() string {
	return a.network
}
func (a textAddr) String() string {
	return a.address
}

type Socket interface {
	// TODO - SetReadDeadline and SetWriteDeadline could be nice to have!

	Read([]byte) (int, error)
	Write([]byte) (int, error)

	Close() error

	Connected() bool
	Closed() bool

	// Blocks until the socket is connected. Returns ErrClosed if it closes instead
	Wait() error
	// Returns a channel that closes once the current connection is lost. It's already closed if the socket isn't connected
	Disconnected() <-chan struct{}
	// Returns a channel that closes once the socket is closed. Sockets from a listener close as soon as they lose their connection, because they can't reconnect
	Done() <-chan struct{}

	// Reads and clears the number egress bytes
	ReadEgress() int64
	// Reads and clears the number ingress bytes
	ReadIngress() int64
	Transport() string

	// LocalAddr returns the local network address, if known.
	LocalAddr() net.Addr

	// RemoteAddr returns the remote network address, if known.
	RemoteAddr() net.Addr
}

// --------------------------------------------------------------------------------
// - Dialer
// --------------------------------------------------------------------------------
func NewDialSocket(dialer Dialer) Socket {
	sock := newPipeSocket(dialer)
	go sock.runDialer()
	return sock
}

type Dialer interface {
	// Dials a new pipe, giving up once the context is done. The context only bounds the dial, the returned pipe outlives it
	DialPipe(context.Context) (Pipe, error)
}

// Dials with each attempt in order, and returns the first pipe that connects
type FallbackDialer []DialAttempt

type DialAttempt struct {
	Dialer Dialer
	Timeout time.Duration // How long this attempt gets to connect before we move on to the next one
}

func (d FallbackDialer) DialPipe(ctx context.Context) (Pipe, error) {
	if len(d) == 0 {
		return nil, errors.New("envoy: FallbackDialer has no attempts")
	}

	var errs []error
	for i, attempt := range d {
		attemptCtx, cancel := context.WithTimeout(ctx, attempt.Timeout)
		pipe, err := attempt.Dialer.DialPipe(attemptCtx)
		cancel()
		if err == nil {
			return pipe, nil
		}

		logger.Warn().Err(err).Int("Attempt", i).Msg("Envoy.FallbackDialer failed to dial")
		errs = append(errs, err)

		if ctx.Err() != nil {
			break // We are out of time for every attempt
		}
	}

	return nil, errors.Join(errs...)
}

// TODO: Just pass host in directly instead of scheme (so we dont have to use this func)
func parseSchemeHost(urlString string) (string, string) {
	// Parse the config
	u, err := url.Parse(urlString)
	if err != nil {
		// TODO - wrap this up in the creation of the dialconfig
		panic(fmt.Sprintf("URL Parsing Error: %v", err))
	}
	return u.Scheme, u.Host
}

// --------------------------------------------------------------------------------
// - Listener
// --------------------------------------------------------------------------------
// For listening for sockets
type ListenConfig struct {
	Url string   // Note: We only use the [scheme]://[host] portion of this
	TlsConfig *tls.Config

	HttpServer *http.Server // Optional, for websockets only. The listener takes it over: it replaces the Handler, and shuts the server down when it closes
	OriginPatterns []string
	IceServers []string
	PublicIP string // WebRTC only: the IPv4 address clients reach the listener at. See rtcnet.ListenConfig
	IceLite bool // WebRTC only: requires IceServers to be empty. See rtcnet.ListenConfig

	// These are generated based on the upper config
	scheme string
	host string
}

func (c *ListenConfig) Listen() (Listener, error) {
	u, err := url.Parse(c.Url)
	if err != nil {
		// TODO - wrap this up in the creation of the dialconfig
		panic(fmt.Sprintf("URL Parsing Error: %v", err))
	}
	c.scheme = u.Scheme
	c.host = u.Host

	if c.scheme == "tcp" || c.scheme == "tcp4" || c.scheme == "tcp6" || c.scheme == "unix" || c.scheme == "unixpacket" {
		return newTcpListener(c)
	} else if c.scheme == "wss" {
		return newWebsocketListener(c)
	} else if c.scheme == "webrtc" {
		return newWebRtcListener(c)
	} else if c.scheme == "webtransport" {
		return newWebTransportListener(c)
	} else if c.scheme == "ws" {
		panic("Not implemented yet")
	} else {
		panic("Unsupported network")
	}
}

// Sockets that a listener has set up, on their way to Accept
type acceptQueue struct {
	pending chan Socket
	ctx context.Context // Canceled with the reason once the listener stops
	cancel context.CancelCauseFunc
}
func newAcceptQueue() acceptQueue {
	ctx, cancel := context.WithCancelCause(context.Background())
	return acceptQueue{
		pending: make(chan Socket),
		ctx: ctx,
		cancel: cancel,
	}
}

// Blocks until the pipe is accepted, or closes it if the listener stops first
func (q *acceptQueue) push(pipe Pipe) {
	sock := newAcceptedSocket(pipe)
	select {
	case q.pending <- sock:
	case <-q.ctx.Done():
		sock.Close()
	}
}

func (q *acceptQueue) Accept() (Socket, error) {
	select {
	case sock := <-q.pending:
		return sock, nil
	case <-q.ctx.Done():
		return nil, context.Cause(q.ctx)
	}
}
