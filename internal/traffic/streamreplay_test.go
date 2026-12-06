package traffic

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func TestStreamReplayTCPUsesRecordedClientChunks(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		data, _ := io.ReadAll(conn)
		_, _ = conn.Write(append([]byte("reply:"), data...))
	}()
	store := NewStreamStore(10, 1<<20)
	id := store.Add(StreamFlow{Device: "pixel", Network: "tcp", Destination: listener.Addr().String(), Chunks: []StreamChunk{{FromClient: true, Payload: []byte("hello")}}})
	result := store.Replay(context.Background(), "pixel", id, StreamReplayOptions{ReadTimeout: 200 * time.Millisecond})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if result.Sent != 5 || result.Received != 11 || string(result.Chunks[1].Payload) != "reply:hello" {
		t.Fatalf("replay result %+v", result)
	}
}
