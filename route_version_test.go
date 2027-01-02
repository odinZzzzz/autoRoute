package autoRoute

import (
	"testing"
	"time"

	"github.com/odinZzzzz/autoRoute/tool"
)

type routeOldInput struct {
	A string
}

type routeNewInput struct {
	B int
}

type routeOldHandler struct {
	AutoHandler
}

func (routeOldHandler) HandlerPre(msg map[string]interface{}) bool {
	return msg["token"] == "old"
}

func (routeOldHandler) Action(msg *routeOldInput) interface{} {
	return map[string]any{"version": "old", "a": msg.A}
}

type routeNewHandler struct {
	AutoHandler
}

func (routeNewHandler) HandlerPre(msg map[string]interface{}) bool {
	return msg["token"] == "new"
}

func (routeNewHandler) Action(msg *routeNewInput) interface{} {
	return map[string]any{"version": "new", "b": msg.B}
}

type invokeOutcome struct {
	result interface{}
	code   int
}

// 请求先按旧版本完成预处理并入队；重新注册为不同入参的新版本后，
// 已接收请求仍必须调用旧方法，不能把旧入参交给新版本导致反射 panic。
func TestQueuedRequestKeepsCapturedRouteVersion(t *testing.T) {
	bootQueue(t, 2*time.Second, 2, 0)
	App.Register("t_version", routeOldHandler{})
	clearGroup(t, "t_version")

	oldOut := make(chan invokeOutcome, 1)
	go func() {
		res, code := App.invoke("t_version", "Action", map[string]any{"token": "old", "A": "from-old"}, nil, false)
		oldOut <- invokeOutcome{res, code}
	}()
	var oldReq *tool.ReqData
	select {
	case oldReq = <-reqChannel:
	case <-time.After(time.Second):
		t.Fatal("旧请求未入队")
	}

	// 同一个组换成不同入参、不同预处理规则的版本。
	App.Register("t_version", routeNewHandler{})
	executeReq(App, oldReq)
	old := <-oldOut
	if old.code != codeOK {
		t.Fatalf("旧请求被新版本污染: code=%d result=%v", old.code, old.result)
	}
	m, ok := old.result.(map[string]any)
	if !ok || m["version"] != "old" || m["a"] != "from-old" {
		t.Fatalf("旧请求结果=%v，期望 old/from-old", old.result)
	}

	// 新请求只能看到新版本，预处理与新入参一致。
	newOut := make(chan invokeOutcome, 1)
	go func() {
		res, code := App.invoke("t_version", "Action", map[string]any{"token": "new", "B": 7}, nil, false)
		newOut <- invokeOutcome{res, code}
	}()
	var newReq *tool.ReqData
	select {
	case newReq = <-reqChannel:
	case <-time.After(time.Second):
		t.Fatal("新请求未入队")
	}
	executeReq(App, newReq)
	got := <-newOut
	if got.code != codeOK {
		t.Fatalf("新版本请求 code=%d result=%v", got.code, got.result)
	}
	m, ok = got.result.(map[string]any)
	if !ok || m["version"] != "new" || m["b"] != 7 {
		t.Fatalf("新版本结果=%v，期望 new/7", got.result)
	}
}
