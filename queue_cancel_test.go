package autoRoute

import (
	"context"
	"testing"
	"time"

	"github.com/odinZzzzz/autoRoute/tool"
)

type queueCancelCtxHandler struct {
	AutoHandler
}

func (queueCancelCtxHandler) Ping(ctx context.Context) interface{} {
	return ctx.Err()
}

type queueCancelLegacyHandler struct {
	AutoHandler
	calls chan string
}

func (h *queueCancelLegacyHandler) Work(msg map[string]interface{}) interface{} {
	h.calls <- msg["kind"].(string)
	return map[string]any{"kind": msg["kind"]}
}

func TestQueueCancelParentContextDoesNotEnqueue(t *testing.T) {
	const group = "queue_cancel_ctx"

	bootQueue(t, time.Second, 1, 0)
	groupQueue := make(chan *tool.ReqData, 1)
	groupChannels = map[string]chan *tool.ReqData{group: groupQueue}
	(&AutoRoute{}).Register(group, queueCancelCtxHandler{})
	clearGroup(t, group)

	parent, cancel := context.WithCancel(context.Background())
	cancel()
	_, code := App.invokeContext(parent, group, "Ping", nil, nil, false)
	if code != codeTimeout {
		t.Fatalf("canceled parent code = %d, want %d", code, codeTimeout)
	}
	if len(groupQueue) != 0 || len(reqChannel) != 0 {
		t.Fatalf("canceled parent occupied queue: group=%d global=%d", len(groupQueue), len(reqChannel))
	}
}

func TestQueueCancelExpiredLegacyRequestSkipsHandler(t *testing.T) {
	const group = "queue_cancel_legacy"

	bootQueue(t, 200*time.Millisecond, 2, 0)
	h := &queueCancelLegacyHandler{calls: make(chan string, 2)}
	(&AutoRoute{}).Register(group, h)
	clearGroup(t, group)

	_, code := App.invoke(group, "Work", map[string]any{"kind": "expired"}, nil, false)
	if code != codeTimeout {
		t.Fatalf("expired invoke code = %d, want %d", code, codeTimeout)
	}

	var expiredReq *tool.ReqData
	select {
	case expiredReq = <-reqChannel:
	case <-time.After(time.Second):
		t.Fatal("expired request was not queued")
	}

	tailDone := make(chan struct {
		result interface{}
		code   int
	}, 1)
	go func() {
		result, tailCode := App.invoke(group, "Work", map[string]any{"kind": "tail"}, nil, false)
		tailDone <- struct {
			result interface{}
			code   int
		}{result, tailCode}
	}()

	var tailReq *tool.ReqData
	select {
	case tailReq = <-reqChannel:
	case <-time.After(time.Second):
		t.Fatal("tail request was not queued")
	}

	drain := make(chan *tool.ReqData, 2)
	drain <- expiredReq
	drain <- tailReq
	close(drain)
	queueWorker(App, drain)

	select {
	case tail := <-tailDone:
		if tail.code != codeOK {
			t.Fatalf("tail invoke code = %d, want %d; result=%v", tail.code, codeOK, tail.result)
		}
		if got := tail.result.(map[string]any)["kind"]; got != "tail" {
			t.Fatalf("tail result kind = %v, want tail", got)
		}
	case <-time.After(time.Second):
		t.Fatal("tail invoke did not complete")
	}

	if len(h.calls) != 1 {
		t.Fatalf("legacy handler calls = %d, want 1 tail call", len(h.calls))
	}
	if got := <-h.calls; got != "tail" {
		t.Fatalf("legacy handler call = %q, want tail", got)
	}
}
