package autoRoute

import (
	"testing"
	"time"

	"github.com/odinZzzzz/autoRoute/tool"
)

func TestQueueMidWhenNotStarted(t *testing.T) {
	prev := reqChannel
	reqChannel = nil
	t.Cleanup(func() { reqChannel = prev })

	res := (&AutoRoute{}).QueueMid(&tool.ReqData{})
	m, ok := res.(map[string]any)
	if !ok || m["code"] != codeInternal {
		t.Errorf("未启动应返回 codeInternal: %v", res)
	}
}

type panicHandler struct {
	AutoHandler
}

func (panicHandler) Boom(msg map[string]interface{}) interface{} {
	panic("boom")
}

func TestQueueWorkerRecoversPanic(t *testing.T) {
	bootQueue(t, 2*time.Second, 10, 1)
	App.Register("t_panic", panicHandler{})
	clearGroup(t, "t_panic")

	res, code := App.invoke("t_panic", "Boom", map[string]any{}, nil, false)
	if code != codeOK {
		t.Fatalf("invoke code=%d", code)
	}
	m, _ := res.(map[string]any)
	if m["code"] != codeInternal {
		t.Errorf("panic 应被 recover 成 codeInternal: %v", res)
	}
}

func TestDeliverBranches(t *testing.T) {
	// ResultChan nil → 直接返回
	deliver(&tool.ReqData{}, "x")

	ch := make(chan interface{}, 1)
	deliver(&tool.ReqData{ResultChan: ch}, "first")
	if got := <-ch; got != "first" {
		t.Errorf("deliver=%v", got)
	}

	// channel 已满 → default 丢弃，不阻塞
	ch <- "fill"
	deliver(&tool.ReqData{ResultChan: ch}, "dropped")
	if got := <-ch; got != "fill" {
		t.Errorf("满 channel 不应被改写: %v", got)
	}
}

func TestParseHandleInvalid(t *testing.T) {
	if _, _, ok := parseHandle("noslash"); ok {
		t.Error("缺 / 应失败")
	}
	h, m, ok := parseHandle("/a/b")
	if !ok || h != "a" || m != "b" {
		t.Errorf("parseHandle(/a/b)=%q %q %v", h, m, ok)
	}
	h2, m2, ok2 := parseHandle("/a/b/c")
	if !ok2 || h2 != "a" || m2 != "b" {
		t.Errorf("多段应取前两段: %q %q %v", h2, m2, ok2)
	}
}

func TestRouteOptionNormalizeDefaults(t *testing.T) {
	o := RouteOption{}
	o.normalize()
	if o.Timeout != 8*time.Second || o.QueueSize != 10 || o.WorkerNum <= 0 {
		t.Errorf("默认值不完整: %+v", o)
	}
	o2 := RouteOption{Timeout: time.Second, QueueSize: 3, WorkerNum: 2}
	o2.normalize()
	if o2.Timeout != time.Second || o2.QueueSize != 3 || o2.WorkerNum != 2 {
		t.Errorf("显式值不应被覆盖: %+v", o2)
	}
}

type boolPtrPreHandler struct {
	AutoHandler
}

func (boolPtrPreHandler) HandlerPre(msg map[string]interface{}) *bool {
	ok := true
	return &ok
}

func (boolPtrPreHandler) Hello(msg map[string]interface{}) interface{} {
	return map[string]any{"ok": true}
}

func TestHandlerPreReturnsBoolPointer(t *testing.T) {
	bootQueue(t, 2*time.Second, 10, 1)
	(&AutoRoute{}).Register("t_ptrpre", boolPtrPreHandler{})
	clearGroup(t, "t_ptrpre")

	res, code := App.invoke("t_ptrpre", "Hello", map[string]any{}, nil, false)
	if code != codeOK {
		t.Fatalf("code=%d res=%v", code, res)
	}
	if m, _ := res.(map[string]any); m["ok"] != true {
		t.Errorf("res=%v", res)
	}
}
