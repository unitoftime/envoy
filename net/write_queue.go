//go:build !js
// +build !js

package net

import (
	"errors"
	"net"
	"sync"
	"time"
)

const (
	maxPendingWrite = 4 << 20 // A connection that has more than this waiting to be sent is treated as dead
	maxIdleWriteBuffer = 256 << 10 // Buffers that grew past this are let go once they are sent, so that one hiccup doesn't hold onto memory for the rest of the connection
	closeTimeout = 5 * time.Second // How long a closing connection gets to deliver what was already written
)

var errWriteBacklog = errors.New("envoy: connection fell too far behind on writes")

// Implemented by connections that discard undelivered writes when they close
type drainer interface {
	drain() // Blocks until the peer has everything that was written, or the connection is closed
}

// Queues writes and sends them from its own goroutine, so that Write never waits on the network. Otherwise every hiccup, or a peer that stopped reading, stalls the caller (on a client that's usually the frame, on a server it's everyone else)
// Because of this, a write that succeeds was only queued. If sending it fails then the connection closes, which fails the read side and every write after it
type writeQueue struct {
	rawConn
	messages bool // If true, each Write is sent with its own write. If false, they are sent together as a stream of bytes

	mu sync.Mutex
	pending writeBatch // Written, but not yet taken by the writer
	err error // Set once the queue stops taking writes
	closeTimer *time.Timer // Cuts off a close that takes too long
	signal chan struct{} // Wakes the writer when there is something pending, or when err is set
}

type writeBatch struct {
	data []byte
	ends []int // Where each message ends in data. Only tracked if the queue sends messages
}

func queueWrites(conn rawConn, messages bool) rawConn {
	q := &writeQueue{
		rawConn: conn,
		messages: messages,
		signal: make(chan struct{}, 1),
	}
	go q.run()
	return q
}

// Queues b to be sent, in order with every other write
func (q *writeQueue) Write(b []byte) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.err != nil {
		return 0, q.err
	}
	if len(q.pending.data) > maxPendingWrite {
		q.stop(errWriteBacklog)
		q.pending = writeBatch{}
		go q.rawConn.Close() // Note: Unblocks the writer. This can wait on the network, so it can't hold up the caller
		return 0, errWriteBacklog
	}

	q.pending.data = append(q.pending.data, b...)
	if q.messages {
		q.pending.ends = append(q.pending.ends, len(q.pending.data))
	}
	q.wake()
	return len(b), nil
}

// Stops taking writes, and closes the connection once everything already written is sent
// Note: Doesn't wait for that to happen, but it's bounded by closeTimeout
func (q *writeQueue) Close() error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.err != nil { return nil } // Already closing
	q.stop(net.ErrClosed)
	q.closeTimer = time.AfterFunc(closeTimeout, func() { q.rawConn.Close() })
	return nil
}

// Note: mu must be held
func (q *writeQueue) stop(err error) {
	q.err = err
	q.wake()
}

func (q *writeQueue) wake() {
	select {
	case q.signal <- struct{}{}:
	default: // The writer is already signaled
	}
}

// Sends everything that is pending until the queue stops, then closes the connection
// Note: The two batches swap roles each time, so nothing is allocated once they have grown
func (q *writeQueue) run() {
	var sending writeBatch
	for range q.signal {
		q.mu.Lock()
		sending, q.pending = q.pending, sending.reset()
		stopped := q.err != nil // Nothing is written after this is set, so this batch is the last one
		q.mu.Unlock()

		err := q.send(sending)
		if err != nil {
			q.mu.Lock()
			if q.err == nil { q.err = err }
			q.pending = writeBatch{}
			q.mu.Unlock()
			break
		}
		if stopped {
			if d, ok := q.rawConn.(drainer); ok { d.drain() }
			break
		}
	}

	q.rawConn.Close() // Note: The read side then fails too, which is how the socket finds out

	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closeTimer != nil {
		q.closeTimer.Stop()
	}
}

func (q *writeQueue) send(batch writeBatch) error {
	if len(batch.data) == 0 { return nil }

	if !q.messages {
		_, err := q.rawConn.Write(batch.data)
		return err
	}

	start := 0
	for _, end := range batch.ends {
		_, err := q.rawConn.Write(batch.data[start:end])
		if err != nil { return err }
		start = end
	}
	return nil
}

func (b writeBatch) reset() writeBatch {
	if cap(b.data) > maxIdleWriteBuffer {
		return writeBatch{}
	}
	return writeBatch{b.data[:0], b.ends[:0]}
}
