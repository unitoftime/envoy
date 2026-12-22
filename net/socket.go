package net

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand"
	"net"
	"time"

	"sync"
	"sync/atomic"
)

const (
	dialTimeout = 30 * time.Second // The longest a single dial can take. Dialers that want to give up sooner bound themselves, see FallbackDialer
	redialInterval = 1 * time.Second // The fastest that a socket redials
)

// --------------------------------------------------------------------------------
// - Transport based sockets
// --------------------------------------------------------------------------------

// One pipe of a socket, from when it connects until it's lost. A socket that reconnects gets a new one, so an error only ever affects the connection it came from
type connection struct {
	pipe Pipe

	// Note: Framed pipes (tcp, webtransport) need their writes, and their reads, to never overlap. See framer
	sendMut sync.Mutex
	recvMut sync.Mutex

	closeOnce sync.Once
	lost chan struct{} // Closed once the connection is lost
}

func (c *connection) alive() bool {
	if c == nil { return false }
	select {
	case <-c.lost:
		return false
	default:
		return true
	}
}

func (c *connection) close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.lost)
		err = c.pipe.Close()
	})
	return err
}

type PipeSocket struct {
	dialer Dialer // Used for redialing. If nil, then the socket can't reconnect and closes once its connection is lost

	ctx context.Context // Canceled once the socket is closed
	cancel context.CancelFunc

	mu sync.Mutex // Guards connecting against a concurrent Close
	changed *sync.Cond // Signaled when the socket connects or closes
	conn atomic.Pointer[connection] // The latest connection, which may already be lost. Nil until the first one

	ingress atomic.Int64
	egress atomic.Int64
}

func newPipeSocket(dialer Dialer) *PipeSocket {
	ctx, cancel := context.WithCancel(context.Background())
	s := &PipeSocket{
		dialer: dialer,
		ctx: ctx,
		cancel: cancel,
	}
	s.changed = sync.NewCond(&s.mu)
	return s
}

// Creates a socket spawned by a listener (as opposed to a dialer). These sockets can't reconnect, the dialer-side socket must reconnect by redialing the listener and getting re-accepted.
func newAcceptedSocket(pipe Pipe) *PipeSocket {
	sock := newPipeSocket(nil)
	sock.connect(pipe)
	return sock
}

// Makes the pipe the socket's connection. If the socket was closed in the meantime then the pipe is closed too
func (s *PipeSocket) connect(pipe Pipe) *connection {
	conn := &connection{
		pipe: pipe,
		lost: make(chan struct{}),
	}

	s.mu.Lock()
	closed := s.Closed()
	if !closed {
		s.conn.Store(conn)
		s.changed.Broadcast()
	}
	s.mu.Unlock()

	if closed {
		conn.close()
	}
	return conn
}

// Drops a connection that failed
func (s *PipeSocket) disconnect(conn *connection) {
	if s.dialer == nil {
		s.Close()
		return
	}
	conn.close()
}

// Keeps the socket connected until it's closed
func (s *PipeSocket) runDialer() {
	// Note: The ticker holds onto one tick, so a connection that lasted a while is redialed right away, but one that keeps failing is paced
	ticker := time.NewTicker(redialInterval)
	defer ticker.Stop()

	for !s.Closed() {
		ctx, cancel := context.WithTimeout(s.ctx, dialTimeout)
		pipe, err := s.dialer.DialPipe(ctx)
		cancel()
		if err == nil {
			<-s.connect(pipe).lost
		} else if !s.Closed() {
			logger.Error().
				Err(err).
				Msg("Envoy.Pipesocket failed to dial")
		}

		select {
		case <-ticker.C:
		case <-s.ctx.Done():
		}
	}
}

func (s *PipeSocket) ReadEgress() int64 {
	return s.egress.Swap(0)
}
func (s *PipeSocket) ReadIngress() int64 {
	return s.ingress.Swap(0)
}

// Returns the transport of the current connection, or an empty string if there isn't one
func (s *PipeSocket) Transport() string {
	conn := s.conn.Load()
	if !conn.alive() { return "" }
	return conn.pipe.Transport()
}

// The address of a socket that hasn't connected yet
var unknownAddr = textAddr{"unknown", "unknown"}

// Note: These keep reporting the last connection after it's lost
func (s *PipeSocket) LocalAddr() net.Addr {
	conn := s.conn.Load()
	if conn == nil { return unknownAddr }
	return conn.pipe.LocalAddr()
}
func (s *PipeSocket) RemoteAddr() net.Addr {
	conn := s.conn.Load()
	if conn == nil { return unknownAddr }
	return conn.pipe.RemoteAddr()
}

func (s *PipeSocket) Connected() bool {
	return s.conn.Load().alive()
}

func (s *PipeSocket) Closed() bool {
	return s.ctx.Err() != nil
}

func (s *PipeSocket) Done() <-chan struct{} {
	return s.ctx.Done()
}

var closedChan = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

func (s *PipeSocket) Disconnected() <-chan struct{} {
	conn := s.conn.Load()
	if conn == nil { return closedChan }
	return conn.lost
}

func (s *PipeSocket) Wait() error {
	if s.Connected() { return nil }

	s.mu.Lock()
	defer s.mu.Unlock()
	for !s.Closed() {
		if s.Connected() { return nil }
		s.changed.Wait()
	}
	return ErrClosed
}

func (s *PipeSocket) Close() error {
	s.mu.Lock()
	s.cancel()
	s.changed.Broadcast()
	conn := s.conn.Load() // Note: Nothing can connect after this, see connect
	s.mu.Unlock()

	if conn == nil { return nil }
	return conn.close()
}

// Returns the connection to use, or the reason that there isn't one
func (s *PipeSocket) current() (*connection, error) {
	conn := s.conn.Load()
	if conn.alive() { return conn, nil }
	if s.Closed() { return nil, ErrClosed }
	return nil, ErrDisconnected
}

func (s *PipeSocket) Write(dat []byte) (int, error) {
	conn, err := s.current()
	if err != nil { return 0, err }

	conn.sendMut.Lock()
	defer conn.sendMut.Unlock()

	// TODO - error if n not big enough
	n, err := conn.pipe.Write(dat)
	if err != nil {
		s.disconnect(conn)
		return 0, errors.Join(ErrNetwork, err)
	}
	s.egress.Add(int64(n))
	return n, nil
}

func (s *PipeSocket) Read(buf []byte) (int, error) {
	conn, err := s.current()
	if err != nil { return 0, err }

	conn.recvMut.Lock()
	defer conn.recvMut.Unlock()

	// TODO - error if buffer wasn't big enough
	n, err := conn.pipe.Read(buf)
	if err != nil {
		s.disconnect(conn)
		if errors.Is(err, io.EOF) {
			return 0, err
		}
		return 0, errors.Join(ErrNetwork, err)
	}
	if s.Closed() {
		return 0, ErrClosed // Note: The pipe can still read for a moment after we close, while it delivers its last writes
	}
	s.ingress.Add(int64(n))

	return n, nil
}

// --------------------------------------------------------------------------------
// - Packetloss code
// --------------------------------------------------------------------------------
type SimSocket struct {
	Socket

	Packetloss float64    // This is the probability that the packet will be lossed for every send/recv
	MinDelay time.Duration // This is the min delay added to every packet sent
	MaxDelay time.Duration // This is the max delay added to every packet sent
	sendDelayErr chan error
}

func NewSimSocket(s Socket) *SimSocket {
	return &SimSocket{
		Socket: s,
		sendDelayErr: make(chan error, 1),
	}
}

func (s *SimSocket) Write(buf []byte) (int, error) {
	if rand.Float64() < s.Packetloss {
		return len(buf), nil // Note: The sender can't tell that a packet was lost
	}

	if s.MaxDelay <= 0 {
		return s.Socket.Write(buf)
	}

	// Else send with delay
	dat := bytes.Clone(buf) // The caller reuses its buffer once we return
	delay := s.MinDelay + time.Duration(rand.Float64() * float64(s.MaxDelay - s.MinDelay))
	time.AfterFunc(delay, func() {
		_, err := s.Socket.Write(dat)
		if err != nil {
			select {
			case s.sendDelayErr <- err:
			default: // There is already an error waiting to be returned
			}
		}
	})

	select {
	case err := <-s.sendDelayErr:
		return 0, err
	default:
		return len(buf), nil
	}
}

// TODO - Add delay to recv
func (s *SimSocket) Read(buf []byte) (int, error) {
	if rand.Float64() < s.Packetloss {
		return 0, nil
	}

	return s.Socket.Read(buf)
}
