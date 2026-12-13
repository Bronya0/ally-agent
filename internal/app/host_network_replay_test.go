package app

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNetworkReplayCursorAndOverflow(t *testing.T) {
	sink, err := newNetworkEventSink("127.0.0.1:0", "secret", 2)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		sink.Emit("run:stream", map[string]any{"sessionId": "s"})
	}
	req := httptest.NewRequest("GET", "/events?since=0", nil)
	if replay, next, reset := sink.replayRequest(req); !reset || next != 3 || len(replay) != 2 || replay[0].Seq != 1 {
		t.Fatal("covered history must require resync")
	}
	req = httptest.NewRequest("GET", "/events", nil)
	req.Header.Set("Last-Event-ID", fmt.Sprintf("%s:1", sink.instance))
	events, next, reset := sink.replayRequest(req)
	if len(events) != 1 || events[0].Seq != 2 || next != 3 || reset {
		t.Fatalf("resume events=%v next=%d reset=%v", events, next, reset)
	}
	req.Header.Set("Last-Event-ID", "previous-process:1")
	if replay, next, reset := sink.replayRequest(req); !reset || next != 3 || len(replay) != 2 || replay[0].Seq != 1 {
		t.Fatal("restart must require resync")
	}
	var out bytes.Buffer
	if err := writeSSE(&out, events[0]); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), fmt.Sprintf("id: %s:2", sink.instance)) {
		t.Fatal(out.String())
	}
	sub := sink.subscribe()
	defer sink.unsubscribe(sub)
	for i := 0; i < subscriberQueueSize+1; i++ {
		sink.Emit("run:done", nil)
	}
	select {
	case <-sub.overflow:
	default:
		t.Fatal("dropping even the final event must signal resync")
	}
}
