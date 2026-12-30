package autoRoute

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/odinZzzzz/autoRoute/tool"
)

type ctxCancelHandler struct {
	AutoHandler
	started chan struct{}
	done    chan error
}

func (h *ctxCancelHandler) Wait(ctx context.Context, msg map[string]interface{}) interface{} {
	close(h.started)
	<-ctx.Done()
	h.done <- ctx.Err()
	return map[string]any{"code": 200}
}

func (h *ctxCancelHandler) Probe(ctx context.Context, msg map[string]interface{}) interface{} {
	_, hasDeadline := ctx.Deadline()
	return map[string]any{"code": 200, "alive": ctx.Err() == nil, "deadline": hasDeadline}
}

// Timeout 触发时 ctx 必须被取消，协作式业务方法可以提前退出；旧方法/worker 仍保持可用。
func TestTimeoutCancelsHandlerContext(t *testing.T) {
	bootQueue(t, 40*time.Millisecond, 4, 1)
	h := &ctxCancelHandler{started: make(chan struct{}), done: make(chan error, 1)}
	(&AutoRoute{}).Register("t_ctx_cancel", h)
	clearGroup(t, "t_ctx_cancel")

	start := time.Now()
	_, code := App.invoke("t_ctx_cancel", "Wait", map[string]any{}, nil, false)
	elapsed := time.Since(start)
	if code != codeTimeout {
		t.Fatalf("expected codeTimeout, got %d", code)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("timeout did not return promptly: %v", elapsed)
	}
	select {
	case <-h.started:
	case <-time.After(time.Second):
		t.Fatal("context handler never started")
	}
	select {
	case err := <-h.done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("handler ctx err = %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(time.Second):
		t.Fatal("handler context was not canceled on Timeout")
	}

	// 同一个 worker 仍可执行下一个请求，且正常执行时 ctx 存活并带 deadline。
	res, code := App.invoke("t_ctx_cancel", "Probe", map[string]any{}, nil, false)
	if code != codeOK {
		t.Fatalf("Probe code = %d", code)
	}
	m := res.(map[string]any)
	if m["alive"] != true || m["deadline"] != true {
		t.Fatalf("Probe = %v, want alive+deadline", m)
	}
}

type ctxOnlyHandler struct {
	AutoHandler
}

func (ctxOnlyHandler) Ping(ctx context.Context) interface{} {
	_, hasDeadline := ctx.Deadline()
	return map[string]any{"code": 200, "alive": ctx.Err() == nil, "deadline": hasDeadline}
}

func TestContextOnlyHandlerAndFncCallFallback(t *testing.T) {
	bootQueue(t, 2*time.Second, 4, 1)
	(&AutoRoute{}).Register("t_ctx_only", ctxOnlyHandler{})
	clearGroup(t, "t_ctx_only")

	res, code := App.invoke("t_ctx_only", "Ping", nil, nil, false)
	if code != codeOK {
		t.Fatalf("ctx-only invoke code = %d", code)
	}
	m := res.(map[string]any)
	if m["alive"] != true || m["deadline"] != true {
		t.Fatalf("ctx-only result = %v", m)
	}

	// 直接调 FncCall 且不填 Ctx：回落 context.Background()，不应 panic 或拿到已取消 ctx。
	res = App.FncCall(&tool.ReqData{HandlerName: "t_ctx_only", MethodName: "Ping"})
	m = res.(map[string]any)
	if m["alive"] != true || m["deadline"] != false {
		t.Fatalf("FncCall fallback result = %v", m)
	}
}

type ctxLoginHandler struct {
	AutoHandler
}

func (ctxLoginHandler) Login(ctx context.Context, msg *testLogin) interface{} {
	return map[string]any{"code": 200, "a": msg.A, "alive": ctx.Err() == nil}
}

func TestContextWithStructArg(t *testing.T) {
	bootQueue(t, 2*time.Second, 4, 1)
	(&AutoRoute{}).Register("t_ctx_login", ctxLoginHandler{})
	clearGroup(t, "t_ctx_login")

	res, code := App.invoke("t_ctx_login", "Login", map[string]any{"A": "x"}, nil, false)
	if code != codeOK {
		t.Fatalf("ctx+struct arg code = %d", code)
	}
	m := res.(map[string]any)
	if m["a"] != "x" || m["alive"] != true {
		t.Fatalf("ctx+struct arg result = %v", m)
	}
}

type badCtxHandler struct {
	AutoHandler
}

func (badCtxHandler) CtxSecond(msg map[string]interface{}, ctx context.Context) interface{} {
	return nil
}

func (badCtxHandler) ThreeParams(msg map[string]interface{}, extra int) interface{} {
	return nil
}

func (badCtxHandler) TooMany(ctx context.Context, msg map[string]interface{}, extra int) interface{} {
	return nil
}

func (badCtxHandler) BadMap(ctx context.Context, msg map[string]string) interface{} {
	return nil
}

func (badCtxHandler) Good(ctx context.Context, msg map[string]interface{}) interface{} {
	return nil
}

func TestRegisterContextSignatureValidation(t *testing.T) {
	(&AutoRoute{}).Register("t_badctx", badCtxHandler{})
	clearGroup(t, "t_badctx")

	m := AutoHandlerMap["t_badctx"]
	for _, name := range []string{"CtxSecond", "ThreeParams", "TooMany", "BadMap"} {
		if _, ok := m[name]; ok {
			t.Fatalf("%s should be skipped at registration", name)
		}
	}
	if _, ok := m["Good"]; !ok {
		t.Fatal("Good(ctx.Context, map) should be registered")
	}
}

type parentCancelHandler struct {
	AutoHandler
	onStart context.CancelFunc
	errCh   chan error
	release chan struct{}
}

func (h *parentCancelHandler) Wait(ctx context.Context, msg map[string]interface{}) interface{} {
	h.onStart() // 确定已开始执行再取消，避免误测成排队取消。
	<-ctx.Done()
	h.errCh <- ctx.Err()
	<-h.release
	return map[string]any{"code": 200}
}

// 父 context 取消（非 Timeout）也要传到业务方法；返回码沿用 codeTimeout，不区分原因。
func TestInvokeContextParentCancellation(t *testing.T) {
	bootQueue(t, 2*time.Second, 4, 1)
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &parentCancelHandler{onStart: cancel, errCh: make(chan error, 1), release: make(chan struct{})}
	(&AutoRoute{}).Register("t_ctx_parent", h)
	clearGroup(t, "t_ctx_parent")
	t.Cleanup(func() { close(h.release) }) // LIFO：先放行业务方法，再执行 bootQueue 的队列清理

	start := time.Now()
	_, code := App.invokeContext(parent, "t_ctx_parent", "Wait", map[string]any{}, nil, false)
	if code != codeTimeout {
		t.Fatalf("parent cancel code = %d, want codeTimeout", code)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("parent cancel returned too late: %v", elapsed)
	}
	select {
	case err := <-h.errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("handler ctx err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("handler did not observe parent cancellation")
	}
}

// HTTP 入口必须把 c.Request.Context() 传进业务方法；客户端断开即取消。
func TestRouteMidPassesRequestContext(t *testing.T) {
	bootQueue(t, 2*time.Second, 4, 1)
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &parentCancelHandler{onStart: cancel, errCh: make(chan error, 1), release: make(chan struct{})}
	(&AutoRoute{}).Register("t_http_ctx", h)
	clearGroup(t, "t_http_ctx")
	t.Cleanup(func() { close(h.release) })

	gin.SetMode(gin.TestMode)
	req := httptest.NewRequest(http.MethodGet, "/t_http_ctx/Wait", nil).WithContext(parent)
	c := newGinCtx(req)
	done := make(chan struct{})
	go func() {
		App.RouteMid(c)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("RouteMid did not return after request context cancellation")
	}
	select {
	case err := <-h.errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("HTTP handler ctx err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("HTTP handler did not observe request cancellation")
	}
}
