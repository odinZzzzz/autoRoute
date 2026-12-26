package autoRoute

import (
	"encoding/json"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/odinZzzzz/autoRoute/tool"
)

type testLogin struct {
	A string
}

type mapHandler struct {
	AutoHandler
}

func (mapHandler) Hello(msg map[string]interface{}) interface{} {
	return map[string]any{"code": 200, "echo": msg["echo"]}
}

type loginHandler struct {
	AutoHandler
}

func (loginHandler) Login(msg *testLogin) interface{} {
	return map[string]any{"code": 200, "a": msg.A}
}

func (loginHandler) HandlerPre(msg map[string]interface{}) bool {
	return msg["token"] == "12306"
}

type slowHandler struct {
	AutoHandler
}

func (slowHandler) Slow(msg map[string]interface{}) interface{} {
	time.Sleep(300 * time.Millisecond)
	return map[string]any{"code": 200}
}

func (slowHandler) Fast(msg map[string]interface{}) interface{} {
	return map[string]any{"code": 200}
}

// bootQueue 重置全局队列环境,每个测试独立调用
func bootQueue(t *testing.T, timeout time.Duration, queueSize, workerNum int) {
	t.Helper()
	previousOpt, previousQueue, previousApp := RouteOpt, reqChannel, App
	RouteOpt = RouteOption{Timeout: timeout, QueueSize: queueSize, WorkerNum: workerNum}
	reqChannel = make(chan *tool.ReqData, queueSize)
	App = &AutoRoute{}
	queue, app := reqChannel, App
	var workers sync.WaitGroup
	for i := 0; i < workerNum; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			queueWorker(app)
		}()
	}
	t.Cleanup(func() {
		close(queue)
		workers.Wait()
		RouteOpt, reqChannel, App = previousOpt, previousQueue, previousApp
	})
}

func clearGroup(t *testing.T, groups ...string) {
	t.Helper()
	t.Cleanup(func() {
		handlerMapMu.Lock()
		defer handlerMapMu.Unlock()
		for _, g := range groups {
			delete(AutoHandlerMap, g)
		}
	})
}

func TestRegisterSkipsHelperMethod(t *testing.T) {
	a := &AutoRoute{}
	a.Register("t_register", &mapHandler{})
	clearGroup(t, "t_register")

	m := AutoHandlerMap["t_register"]
	if m == nil {
		t.Fatal("group not registered")
	}
	if _, ok := m["Hello"]; !ok {
		t.Fatal("Hello should be registered")
	}
	if _, ok := m["Suc"]; ok {
		t.Fatal("Suc helper method should not be registered as an API")
	}
}

func TestInvokeMapParam(t *testing.T) {
	bootQueue(t, 2*time.Second, 10, 2)
	(&AutoRoute{}).Register("t_map", mapHandler{})
	clearGroup(t, "t_map")

	res, code := App.invoke("t_map", "Hello", map[string]any{"echo": "hi"}, nil, false)
	if code != codeOK {
		t.Fatalf("expected codeOK, got %d", code)
	}
	data := res.(map[string]any)
	if data["echo"] != "hi" {
		t.Fatalf("echo mismatch: %v", data["echo"])
	}
}

func TestInvokeStructPointerAndPreHandler(t *testing.T) {
	bootQueue(t, 2*time.Second, 10, 2)
	(&AutoRoute{}).Register("t_login", &loginHandler{})
	clearGroup(t, "t_login")

	// 缺少 token,预处理拦截
	_, code := App.invoke("t_login", "Login", map[string]any{"A": "x"}, nil, false)
	if code != codeReject {
		t.Fatalf("expected codeReject, got %d", code)
	}

	// token 正确,参数自动映射到结构体指针
	res, code := App.invoke("t_login", "Login", map[string]any{"A": "x", "token": "12306"}, nil, false)
	if code != codeOK {
		t.Fatalf("expected codeOK, got %d", code)
	}
	if res.(map[string]any)["a"] != "x" {
		t.Fatalf("struct param mismatch: %v", res)
	}
}

func TestHandlerPreNotCallable(t *testing.T) {
	bootQueue(t, 2*time.Second, 10, 2)
	(&AutoRoute{}).Register("t_pre", &loginHandler{})
	clearGroup(t, "t_pre")

	_, code := App.invoke("t_pre", "HandlerPre", map[string]any{"token": "12306"}, nil, false)
	if code != codeNotFound {
		t.Fatalf("HandlerPre should not be directly callable, got %d", code)
	}
}

func TestNotFound(t *testing.T) {
	bootQueue(t, 2*time.Second, 10, 2)
	_, code := App.invoke("t_missing", "NoMethod", nil, nil, false)
	if code != codeNotFound {
		t.Fatalf("expected codeNotFound, got %d", code)
	}
}

func TestTimeoutKeepsWorkerAlive(t *testing.T) {
	bootQueue(t, 50*time.Millisecond, 10, 2)
	(&AutoRoute{}).Register("t_slow", slowHandler{})
	clearGroup(t, "t_slow")

	start := time.Now()
	_, code := App.invoke("t_slow", "Slow", map[string]any{}, nil, false)
	if code != codeTimeout {
		t.Fatalf("expected codeTimeout, got %d", code)
	}
	if time.Since(start) > 250*time.Millisecond {
		t.Fatalf("timeout did not return early: %v", time.Since(start))
	}

	// 等待被超时的业务方法执行完,确认消费协程未被关闭的 channel 打崩
	time.Sleep(400 * time.Millisecond)
	res, code := App.invoke("t_slow", "Fast", map[string]any{}, nil, false)
	if code != codeOK {
		t.Fatalf("worker died after timeout: code=%d res=%v", code, res)
	}
}

func TestQueueFullReturnsBusy(t *testing.T) {
	bootQueue(t, 2*time.Second, 1, 0)
	(&AutoRoute{}).Register("t_busy", slowHandler{})
	clearGroup(t, "t_busy")

	// 0 workers: fill the bounded queue synchronously, without a producer
	// goroutine, sleeps, or a race between test cleanup and a late enqueue.
	queued := &tool.ReqData{HandlerName: "t_busy", MethodName: "Slow"}
	if err := App.QueueMid(queued); err != nil {
		t.Fatalf("expected first request to be admitted, got %v", err)
	}
	if len(reqChannel) != 1 {
		t.Fatalf("expected the queue to be full, got %d", len(reqChannel))
	}

	_, code := App.invoke("t_busy", "Slow", map[string]any{}, nil, false)
	if code != codeBusy {
		t.Fatalf("expected codeBusy, got %d", code)
	}
	if len(reqChannel) != 1 {
		t.Fatalf("rejected request changed queue length: %d", len(reqChannel))
	}
	if got := <-reqChannel; got != queued {
		t.Fatal("rejected request displaced the previously admitted request")
	}
}

func TestWSRequestBase64Payload(t *testing.T) {
	var req wsParam
	wire := []byte(`{"handle":"demo/Test","req_id":1,"data":"eyJhIjoiaGVsbG8ifQ=="}`)
	if err := json.Unmarshal(wire, &req); err != nil {
		t.Fatalf("decode documented WebSocket request: %v", err)
	}
	if req.Handle != "demo/Test" || req.ReqId != 1 {
		t.Fatalf("handle/request ID mismatch: %#v", req)
	}
	var payload map[string]any
	if err := json.Unmarshal(req.Data, &payload); err != nil || payload["a"] != "hello" {
		t.Fatalf("Base64 data must decode to JSON parameters: %v, %v", payload, err)
	}
	if err := json.Unmarshal([]byte(`{"handle":"demo/Test","req_id":1,"data":{"a":"hello"}}`), &wsParam{}); err == nil {
		t.Fatal("JSON object must not be accepted as the []byte wire field")
	}
}

func TestFncCallNotFound(t *testing.T) {
	bootQueue(t, 2*time.Second, 10, 0)
	res := App.FncCall(&tool.ReqData{HandlerName: "t_none", MethodName: "X"})
	if res.(map[string]any)["code"] != codeNotFound {
		t.Fatalf("expected 404, got %v", res)
	}
}

type invalidHandler struct {
	AutoHandler
}

func (invalidHandler) BadNum(msg map[string]interface{}, extra int) interface{} {
	return nil
}

func (invalidHandler) BadMap(msg map[string]string) interface{} {
	return nil
}

func (invalidHandler) BadScalar(msg int) interface{} {
	return nil
}

func (invalidHandler) Good(msg map[string]interface{}) interface{} {
	return map[string]any{"code": 200}
}

func TestRegisterSkipsInvalidSignatures(t *testing.T) {
	(&AutoRoute{}).Register("t_invalid", invalidHandler{})
	clearGroup(t, "t_invalid")

	m := AutoHandlerMap["t_invalid"]
	for _, name := range []string{"BadNum", "BadMap", "BadScalar"} {
		if _, ok := m[name]; ok {
			t.Fatalf("%s should be skipped at registration", name)
		}
	}
	if _, ok := m["Good"]; !ok {
		t.Fatal("Good should be registered")
	}
}

type badPreHandler struct {
	AutoHandler
}

func (badPreHandler) HandlerPre(msg map[string]string) bool {
	return true
}

func (badPreHandler) OK(msg map[string]interface{}) interface{} {
	return map[string]any{"code": 200}
}

func TestRegisterSkipsInvalidPreHandler(t *testing.T) {
	(&AutoRoute{}).Register("t_badpre", badPreHandler{})
	clearGroup(t, "t_badpre")

	m := AutoHandlerMap["t_badpre"]
	if _, ok := m["HandlerPre"]; ok {
		t.Fatal("invalid HandlerPre should be skipped")
	}
	if _, ok := m["OK"]; !ok {
		t.Fatal("OK should be registered")
	}
}

type protoHandler struct {
	AutoHandler
}

func (protoHandler) Login(msg *testLogin) interface{} {
	return map[string]any{"code": 200}
}

func TestRegisterProtoRequiresMessage(t *testing.T) {
	RouteOpt.UseProto = true
	defer func() { RouteOpt.UseProto = false }()

	(&AutoRoute{}).Register("t_proto", protoHandler{})
	clearGroup(t, "t_proto")
	if _, ok := AutoHandlerMap["t_proto"]["Login"]; ok {
		t.Fatal("plain struct should be rejected in proto mode")
	}
}

func TestInvokeProtoPlainStructReturnsParamError(t *testing.T) {
	bootQueue(t, 2*time.Second, 10, 2)
	RouteOpt.UseProto = true
	defer func() { RouteOpt.UseProto = false }()

	// 绕过注册校验直接注入,验证 invoke 层的类型安全兜底
	AutoHandlerMap["t_proto_raw"] = map[string]handlerData{
		"Login": {Name: "Login", Define: reflect.TypeOf(testLogin{}), InType: reflect.TypeOf(&testLogin{}), Handler: protoHandler{}},
	}
	clearGroup(t, "t_proto_raw")

	_, code := App.invoke("t_proto_raw", "Login", nil, []byte("bad"), true)
	if code != codeParam {
		t.Fatalf("expected codeParam, got %d", code)
	}
}

func TestBuildArgRejectsUnsupportedMap(t *testing.T) {
	if _, ok := buildArg(reflect.TypeOf(map[string]string{}), map[string]any{"a": "1"}); ok {
		t.Fatal("map[string]string should be rejected")
	}
	if _, ok := buildArg(reflect.TypeOf(map[string]interface{}{}), map[string]any{"a": "1"}); !ok {
		t.Fatal("map[string]interface{} should be accepted")
	}
}

type noParamHandler struct {
	AutoHandler
}

func (noParamHandler) Ping() interface{} {
	return map[string]any{"code": 200, "pong": true}
}

func TestInvokeNoParamMethod(t *testing.T) {
	bootQueue(t, 2*time.Second, 10, 2)
	(&AutoRoute{}).Register("t_noparam", noParamHandler{})
	clearGroup(t, "t_noparam")

	res, code := App.invoke("t_noparam", "Ping", map[string]any{}, nil, false)
	if code != codeOK {
		t.Fatalf("expected codeOK, got %d", code)
	}
	if res.(map[string]any)["pong"] != true {
		t.Fatalf("unexpected result: %v", res)
	}
}
