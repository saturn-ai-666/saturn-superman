package traffic

import (
	"context"
	"errors"
	"io"
	"net"
	"time"
)

// StreamReplayOptions controls replay of a retained raw TCP/UDP flow. The
// original destination is used by default; Dial is injectable for local
// tests, a replay lab, or a controlled upstream proxy.
type StreamReplayOptions struct {
	Dial        func(context.Context, string, string) (net.Conn, error)
	Timeout     time.Duration
	ReadTimeout time.Duration
	MaxBytes    int
}

type StreamReplayResult struct {
	ID          string
	Started     time.Time
	Ended       time.Time
	Network     string
	Destination string
	Sent        int64
	Received    int64
	Chunks      []StreamChunk
	Err         error
}

// Replay replays client-originated chunks from one retained raw flow. TCP is
// half-closed after the recorded client bytes, then read until EOF/deadline;
// UDP sends each client datagram and reads one response datagram. The bounded
// result keeps replay from becoming an unbounded second capture.
func (s *StreamStore) Replay(ctx context.Context, device, id string, opt StreamReplayOptions) StreamReplayResult {
	result := StreamReplayResult{ID: id, Started: time.Now()}
	if s == nil {
		result.Err = errors.New("traffic: nil stream store")
		return result
	}
	var flow StreamFlow
	for _, candidate := range s.Flows(device) {
		if candidate.ID == id {
			flow = candidate
			break
		}
	}
	if flow.ID == "" {
		result.Err = ErrGone
		result.Ended = time.Now()
		return result
	}
	result.Network, result.Destination = flow.Network, flow.Destination
	if ctx == nil {
		ctx = context.Background()
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 10 * time.Second
	}
	if opt.ReadTimeout <= 0 {
		opt.ReadTimeout = 750 * time.Millisecond
	}
	if opt.MaxBytes <= 0 {
		opt.MaxBytes = 1 << 20
	}
	dial := opt.Dial
	if dial == nil {
		dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, address)
		}
	}
	replayCtx, cancel := context.WithTimeout(ctx, opt.Timeout)
	defer cancel()
	conn, err := dial(replayCtx, flow.Network, flow.Destination)
	if err != nil {
		result.Err, result.Ended = err, time.Now()
		return result
	}
	defer conn.Close()
	clientChunks := make([]StreamChunk, 0, len(flow.Chunks))
	for _, chunk := range flow.Chunks {
		if chunk.FromClient {
			clientChunks = append(clientChunks, chunk)
		}
	}
	if len(clientChunks) == 0 {
		result.Err, result.Ended = errors.New("traffic: stream has no client data"), time.Now()
		return result
	}
	if flow.Network == "udp" {
		result.Err = replayUDP(replayCtx, conn, clientChunks, &result, opt)
	} else if flow.Network == "tcp" {
		result.Err = replayTCP(replayCtx, conn, clientChunks, &result, opt)
	} else {
		result.Err = errors.New("traffic: unsupported stream replay network " + flow.Network)
	}
	result.Ended = time.Now()
	return result
}

func replayTCP(ctx context.Context, conn net.Conn, chunks []StreamChunk, result *StreamReplayResult, opt StreamReplayOptions) error {
	for _, chunk := range chunks {
		if err := contextErr(ctx); err != nil {
			return err
		}
		if len(chunk.Payload) == 0 {
			continue
		}
		n, err := conn.Write(chunk.Payload)
		result.Sent += int64(n)
		result.Chunks = append(result.Chunks, StreamChunk{At: time.Now(), FromClient: true, Payload: append([]byte(nil), chunk.Payload[:n]...), Cut: chunk.Cut || n < len(chunk.Payload)})
		if err != nil {
			return err
		}
	}
	if c, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = c.CloseWrite()
	}
	_ = conn.SetReadDeadline(time.Now().Add(opt.ReadTimeout))
	return readStreamReplies(ctx, conn, result, opt.MaxBytes)
}

func replayUDP(ctx context.Context, conn net.Conn, chunks []StreamChunk, result *StreamReplayResult, opt StreamReplayOptions) error {
	for _, chunk := range chunks {
		if err := contextErr(ctx); err != nil {
			return err
		}
		n, err := conn.Write(chunk.Payload)
		result.Sent += int64(n)
		result.Chunks = append(result.Chunks, StreamChunk{At: time.Now(), FromClient: true, Payload: append([]byte(nil), chunk.Payload[:n]...), Cut: chunk.Cut || n < len(chunk.Payload)})
		if err != nil {
			return err
		}
		_ = conn.SetReadDeadline(time.Now().Add(opt.ReadTimeout))
		if err := readStreamReplies(ctx, conn, result, opt.MaxBytes); err != nil && !errors.Is(err, net.ErrClosed) {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return err
		}
	}
	return nil
}

func readStreamReplies(ctx context.Context, conn net.Conn, result *StreamReplayResult, maxBytes int) error {
	buf := make([]byte, 32<<10)
	for result.Received < int64(maxBytes) {
		if err := contextErr(ctx); err != nil {
			return err
		}
		n, err := conn.Read(buf)
		if n > 0 {
			room := maxBytes - int(result.Received)
			cut := n > room
			if cut {
				n = room
			}
			if n > 0 {
				result.Received += int64(n)
				result.Chunks = append(result.Chunks, StreamChunk{At: time.Now(), FromClient: false, Payload: append([]byte(nil), buf[:n]...), Cut: cut})
			}
			if cut {
				return nil
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
	return nil
}

func contextErr(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}
