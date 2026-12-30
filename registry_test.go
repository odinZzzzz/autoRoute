package autoRoute

import (
	"testing"
	"time"

	"github.com/odinZzzzz/autoRoute/tool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

type counterHandler struct {
	AutoHandler
	count int
}

func (h *counterHandler) Next() int {
	h.count++
	return h.count
}
func (h counterHandler) Current() int { return h.count }

func TestReceiverMethodSet(t *testing.T) {
	app := &AutoRoute{}
	clearGroup(t, "counter", "value")
	h := &counterHandler{}
	app.Register("counter", h)
	app.Register("value", *h)
	if _, ok := AutoHandlerMap["counter"]["Suc"]; ok {
		t.Fatal("helper exposed on pointer")
	}
	if _, ok := AutoHandlerMap["value"]["Next"]; ok {
		t.Fatal("a value must not expose pointer-only methods")
	}
	req := &tool.ReqData{HandlerName: "counter", MethodName: "Next"}
	if got := app.FncCall(req); got != 1 || h.count != 1 {
		t.Fatalf("pointer receiver: got %v, count %d", got, h.count)
	}
	req.MethodName = "Current"
	if got := app.FncCall(req); got != 1 {
		t.Fatalf("value method on pointer read stale state: %v", got)
	}
	app.Register("counter", &counterHandler{count: 42})
	if got := app.FncCall(req); got != 42 {
		t.Fatalf("re-registration kept old receiver: %v", got)
	}
}

type messageHandler struct{}

func (messageHandler) Echo(v *wrapperspb.StringValue) string { return v.Value }
func (messageHandler) Ping() string                          { return "pong" }

func TestInvokeProtoMessage(t *testing.T) {
	bootQueue(t, time.Second, 2, 1)
	RouteOpt.UseProto = true
	clearGroup(t, "message")
	App.Register("message", messageHandler{})
	raw, err := proto.Marshal(wrapperspb.String("hello"))
	if err != nil {
		t.Fatal(err)
	}
	got, code := App.invoke("message", "Echo", nil, raw, true)
	if got != "hello" || code != codeOK {
		t.Fatalf("got %v, code %d", got, code)
	}
	got, code = App.invoke("message", "Ping", nil, nil, true)
	if got != "pong" || code != codeOK {
		t.Fatalf("no-arg proto: got %v, code %d", got, code)
	}
}

type noArgPreHandler struct{}

func (noArgPreHandler) HandlerPre() bool { return true }

func TestRegisterChecksReceiverAndPreArity(t *testing.T) {
	app := &AutoRoute{}
	clearGroup(t, "bad_receiver", "bad_arity")
	for _, h := range []any{nil, (*counterHandler)(nil), new(int)} {
		if app.registerHandler("bad_receiver", h) != nil {
			t.Errorf("accepted %T", h)
		}
	}
	if _, ok := app.registerHandler("bad_arity", noArgPreHandler{})["HandlerPre"]; ok {
		t.Error("registered HandlerPre without a parameter")
	}
}

type lookupHandler struct{}

func (lookupHandler) Read() int { return 42 }

func BenchmarkFncCall(b *testing.B) {
	app := &AutoRoute{}
	app.Register("bench", lookupHandler{})
	b.Cleanup(func() { delete(AutoHandlerMap, "bench") })
	req := &tool.ReqData{HandlerName: "bench", MethodName: "Read"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if app.FncCall(req) != 42 {
			b.Fatal("unexpected result")
		}
	}
}
