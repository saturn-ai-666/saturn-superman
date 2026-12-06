package traffic

import (
	"bytes"
	"testing"
)

func TestStreamBundleImportRegeneratesIDs(t *testing.T) {
	source := NewStreamStore(10, 1<<20)
	source.Add(StreamFlow{Device: "pixel", Network: "udp", Destination: "203.0.113.8:443", Chunks: []StreamChunk{{Payload: []byte("hello")}}})
	var buf bytes.Buffer
	if err := source.ExportJSON(&buf, "pixel", false); err != nil {
		t.Fatal(err)
	}
	bundle, err := DecodeStreamBundle(&buf)
	if err != nil {
		t.Fatal(err)
	}
	dest := NewStreamStore(10, 1<<20)
	ids := dest.ImportStreamBundle(bundle)
	if len(ids) != 1 || ids[0] != "stream-1" {
		t.Fatalf("import ids %v", ids)
	}
	flows := dest.Flows("pixel")
	if len(flows) != 1 || string(flows[0].Chunks[0].Payload) != "hello" {
		t.Fatalf("imported flows %+v", flows)
	}
}
