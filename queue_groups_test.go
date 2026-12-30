package autoRoute

import (
	"testing"
	"time"

	"github.com/odinZzzzz/autoRoute/tool"
)

func TestGroupQueueRoutingAndIsolation(t *testing.T) {
	prevOpt, prevQueue, prevApp, prevGroups := RouteOpt, reqChannel, App, groupChannels
	t.Cleanup(func() { RouteOpt, reqChannel, App, groupChannels = prevOpt, prevQueue, prevApp, prevGroups })

	RouteOpt = RouteOption{}
	reqChannel = make(chan *tool.ReqData, 2)
	groupChannels = map[string]chan *tool.ReqData{"g1": make(chan *tool.ReqData, 1)}
	App = &AutoRoute{}

	// g1 走自己的队列（容量 1）：第一次成功，第二次满 → busy
	if busy := App.QueueMid(&tool.ReqData{HandlerName: "g1"}); busy != nil {
		t.Fatalf("g1 first: %v", busy)
	}
	if busy := App.QueueMid(&tool.ReqData{HandlerName: "g1"}); busy == nil {
		t.Fatal("g1 独立队列满应 busy")
	}

	// 全局队列不受 g1 打满影响（容量 2）
	if busy := App.QueueMid(&tool.ReqData{HandlerName: "other"}); busy != nil {
		t.Fatalf("other first: %v", busy)
	}
	if busy := App.QueueMid(&tool.ReqData{HandlerName: "other2"}); busy != nil {
		t.Fatalf("other second: %v", busy)
	}
	if busy := App.QueueMid(&tool.ReqData{HandlerName: "other3"}); busy == nil {
		t.Fatal("全局队列满应 busy")
	}
}

func TestStartQueueWatchBuildsGroupQueues(t *testing.T) {
	prevOpt, prevQueue, prevApp, prevGroups := RouteOpt, reqChannel, App, groupChannels
	t.Cleanup(func() { RouteOpt, reqChannel, App, groupChannels = prevOpt, prevQueue, prevApp, prevGroups })

	RouteOpt = RouteOption{
		Timeout: 2 * time.Second, QueueSize: 3, WorkerNum: 1,
		Groups: map[string]QueueOption{
			"g_fast": {QueueSize: 5, WorkerNum: 2},
			"g_zero": {}, // 零值 → 回落全局 QueueSize/WorkerNum
		},
	}
	reqChannel = make(chan *tool.ReqData, 3)
	groupChannels = nil
	App = &AutoRoute{}
	App.Register("g_fast", mapHandler{})
	clearGroup(t, "g_fast")
	App.Register("g_zero", mapHandler{})
	clearGroup(t, "g_zero")
	startQueueWatch(App)

	// 关闭全部队列让 worker 退出（先于 restore globals 的 cleanup 执行）
	t.Cleanup(func() {
		for _, ch := range groupChannels {
			close(ch)
		}
		close(reqChannel)
	})

	if len(groupChannels) != 2 {
		t.Fatalf("groupChannels=%d", len(groupChannels))
	}
	if cap(groupChannels["g_fast"]) != 5 {
		t.Errorf("g_fast cap=%d", cap(groupChannels["g_fast"]))
	}
	if cap(groupChannels["g_zero"]) != 3 {
		t.Errorf("g_zero cap=%d want 3（回落全局 QueueSize）", cap(groupChannels["g_zero"]))
	}

	// invoke 走分组队列（队列有独立 worker）：结果正确
	res, code := App.invoke("g_fast", "Hello", map[string]any{"echo": "grp"}, nil, false)
	if code != codeOK {
		t.Fatalf("g_fast invoke code=%d res=%v", code, res)
	}
	if m := res.(map[string]any); m["echo"] != "grp" {
		t.Errorf("g_fast res=%v", res)
	}
	if res, code := App.invoke("g_zero", "Hello", map[string]any{"echo": "z"}, nil, false); code != codeOK {
		t.Fatalf("g_zero invoke code=%d res=%v", code, res)
	}
}
