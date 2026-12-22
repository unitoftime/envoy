package net

import (
	"context"
	"crypto/tls"
)

// A webtransport pipe is one session carrying one bidirectional stream. The stream is reliable and ordered, and we frame it into messages.
// Unlike webrtc there is no signaling, ICE, DTLS or SCTP underneath, just a QUIC connection
// Closing a session discards whatever its stream hasn't delivered yet. So the side that closes only finishes its stream, and the other side closes the session once it has read to the end of it

type WebTransportDialer struct {
	Url string
	TlsConfig *tls.Config // Note: Unused in the browser, which only trusts certs from its own roots
}
func (d WebTransportDialer) DialPipe(ctx context.Context) (Pipe, error) {
	_, host := parseSchemeHost(d.Url)
	stream, err := dialWtStream(ctx, "https://" + host + "/", d.TlsConfig)
	if err != nil {
		return nil, err
	}
	pipe := newWtPipe(stream)

	// A stream is only announced to the listener once something is written to it, so we open it with an empty message. The listener consumes it before it accepts the pipe
	_, err = pipe.Write(nil)
	if err != nil {
		pipe.Close()
		return nil, err
	}

	return pipe, nil
}

func newWtPipe(stream rawConn) Pipe {
	return newFramedPipe(stream, "webtransport")
}
