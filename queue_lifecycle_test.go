package autoRoute

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/odinZzzzz/autoRoute/tool"
)

func TestQueueWatchStopReclaimsWorkers(t *testing.T) {
	prevOpt, prevQueue, prevApp, prevGroups := RouteOpt, reqChannel, App, groupChannels
	t.Cleanup(func() { RouteOpt, reqChannel, App, groupChannels = prevOpt, prevQueue, prevApp, prevGroups })

	RouteOpt = RouteOption{
		QueueSize: 2,
		WorkerNum: 2,
		Groups:    map[string]QueueOption{"g": {QueueSize: 1, WorkerNum: 2}},
	}
	reqChannel = make(chan *tool.ReqData, 2)
	groupChannels = nil
	App = &AutoRoute{}

	watch := startQueueWatch(App)
	if len(groupChannels) != 1 {
		t.Fatalf("分组队列未建立: %+v", groupChannels)
	}
	watch.stopWorkers()
	watch.stopWorkers() // 幂等：重复停不应 close 两次
	done := make(chan struct{})
	go func() {
		watch.wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("停止后 worker 未退出")
	}
}

type lifecycleHandler struct {
	AutoHandler
	tag string
}

func (h lifecycleHandler) Fast(msg map[string]interface{}) interface{} {
	return map[string]any{"code": 200, "tag": h.tag}
}

func waitHTTPTag(t *testing.T, client *http.Client, url, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err := client.Get(url)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if strings.Contains(string(body), `"tag":"`+want+`"`) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("服务未返回 tag=%s: url=%s err=%v", want, url, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 第一次启动带分组，停服后第二次启动禁用分组：新服务必须用新队列，
// 不能沿用上一轮的 groupChannels，也不能依赖旧 worker。
func TestStartServerResetsStaleGroupQueues(t *testing.T) {
	prevOpt, prevQueue, prevApp, prevGroups := RouteOpt, reqChannel, App, groupChannels
	t.Cleanup(func() { RouteOpt, reqChannel, App, groupChannels = prevOpt, prevQueue, prevApp, prevGroups })
	clearGroup(t, "lifecycle")
	client := &http.Client{Timeout: time.Second}

	start := func(tag string, withGroup bool) (chan struct{}, chan struct{}, string) {
		port := freeTCPPort(t)
		stop := make(chan struct{})
		done := make(chan struct{})
		opt := RouteOption{Timeout: time.Second, QueueSize: 2, WorkerNum: 1}
		if withGroup {
			opt.Groups = map[string]QueueOption{"lifecycle": {QueueSize: 1, WorkerNum: 1}}
		}
		go func() {
			defer close(done)
			StartServer(StartOption{
				Port:            port,
				Host:            "127.0.0.1",
				InitHandler:     func(r *AutoRoute) { r.Register("lifecycle", lifecycleHandler{tag: tag}) },
				Option:          opt,
				ShutdownTimeout: 500 * time.Millisecond,
				Stop:            stop,
			})
		}()
		return stop, done, fmt.Sprintf("http://127.0.0.1:%d/lifecycle/Fast", port)
	}

	stopA, doneA, urlA := start("A", true)
	waitHTTPTag(t, client, urlA, "A")
	close(stopA)
	select {
	case <-doneA:
	case <-time.After(2 * time.Second):
		t.Fatal("第一次服务未退出")
	}

	stopB, doneB, urlB := start("B", false)
	waitHTTPTag(t, client, urlB, "B")
	close(stopB)
	select {
	case <-doneB:
	case <-time.After(2 * time.Second):
		t.Fatal("第二次服务未退出")
	}
}
