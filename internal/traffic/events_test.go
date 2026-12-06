package traffic

import (
	"context"
	"sync"
	"testing"
)

func TestPluginRegistryOrdersAndCanMutateEvent(t *testing.T) {
	r := NewPluginRegistry()
	var mu sync.Mutex
	var got []string
	if err := r.Add("b", PluginFunc(func(_ context.Context, e *Event) error {
		mu.Lock()
		got = append(got, "b:"+string(e.Kind))
		mu.Unlock()
		return nil
	})); err != nil {
		t.Fatal(err)
	}
	if err := r.Add("a", PluginFunc(func(_ context.Context, e *Event) error {
		mu.Lock()
		got = append(got, "a:"+string(e.Kind))
		mu.Unlock()
		e.Request.Method = "PATCH"
		return nil
	})); err != nil {
		t.Fatal(err)
	}
	rq := &Request{Method: "GET"}
	if err := r.Emit(context.Background(), &Event{Kind: EventRequestHeaders, Request: rq}); err != nil {
		t.Fatal(err)
	}
	if rq.Method != "PATCH" {
		t.Fatalf("plugin mutation lost: %q", rq.Method)
	}
	if want := "a:requestheaders,b:requestheaders"; joinEvents(got) != want {
		t.Fatalf("order %q, want %q", joinEvents(got), want)
	}
}

func joinEvents(v []string) string {
	if len(v) == 0 {
		return ""
	}
	out := v[0]
	for _, s := range v[1:] {
		out += "," + s
	}
	return out
}
