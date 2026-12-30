package autoRoute

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// Exercise the real WebSocket transport over an isolated loopback connection.
func testWSConnection(t *testing.T, app *AutoRoute) *websocket.Conn {
	t.Helper()
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			msgType, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			app.RouteWSMid(conn, msgType, data)
		}
	}))
	t.Cleanup(server.Close)
	dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	conn, _, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial loopback WebSocket: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("WebSocket handler failed to stop before test cleanup")
		}
	})
	return conn
}

type wsTestResponse struct {
	ReqId int `json:"req_id"`
	Data  struct {
		Code int    `json:"code"`
		Echo string `json:"echo"`
	} `json:"data"`
}

func exchangeTestWS(t *testing.T, conn *websocket.Conn, request string) wsTestResponse {
	t.Helper()
	if err := conn.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(request)); err != nil {
		t.Fatalf("send WebSocket request: %v", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	msgType, wire, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read WebSocket response: %v", err)
	}
	if msgType != websocket.TextMessage {
		t.Fatalf("expected JSON text response, got type %d", msgType)
	}
	var response wsTestResponse
	if err := json.Unmarshal(wire, &response); err != nil {
		t.Fatalf("decode WebSocket response: %v", err)
	}
	return response
}

type wsValidationHandler struct {
	calls, preCalls *atomic.Int32
}

func (h wsValidationHandler) HandlerPre(map[string]any) bool {
	h.preCalls.Add(1)
	return true
}

func (h wsValidationHandler) Echo(params map[string]any) map[string]any {
	h.calls.Add(1)
	return map[string]any{"code": codeOK, "echo": params["a"]}
}

func (h wsValidationHandler) Ping() map[string]any {
	h.calls.Add(1)
	return map[string]any{"code": codeOK}
}

func TestWSRejectsInvalidJSONBeforeDispatch(t *testing.T) {
	bootQueue(t, time.Second, 10, 1)
	var calls, preCalls atomic.Int32
	App.Register("t_ws_validation", wsValidationHandler{
		calls: &calls, preCalls: &preCalls,
	})
	clearGroup(t, "t_ws_validation")
	conn := testWSConnection(t, App)

	tests := []struct {
		name, method, inner string
		code                int
		echo                string
	}{
		{"malformed", "Echo", `{"a":`, codeParam, ""},
		{"partial_decode", "Echo", `{"a":"hello","num":1e10000}`, codeParam, ""},
		{"array", "Echo", `[1]`, codeParam, ""},
		{"string", "Echo", `"text"`, codeParam, ""},
		{"number", "Ping", `123`, codeParam, ""},
		{"boolean", "Ping", `true`, codeParam, ""},
		{"json_null", "Ping", `null`, codeParam, ""},
		{"whitespace", "Ping", `  `, codeParam, ""},
		{"valid_object_after_invalid", "Echo", `{"a":"hello"}`, codeOK, "hello"},
		{"empty_object", "Ping", `{}`, codeOK, ""},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := i + 1
			handle := "t_ws_validation/" + tt.method
			request, err := json.Marshal(map[string]any{"handle": handle, "req_id": id, "data": []byte(tt.inner)})
			if err != nil {
				t.Fatal(err)
			}
			beforeCalls, beforePre := calls.Load(), preCalls.Load()
			got := exchangeTestWS(t, conn, string(request))
			wantCalls, wantPre := beforeCalls, beforePre
			if tt.code == codeOK {
				wantCalls++
				wantPre++
			}
			if calls.Load() != wantCalls || preCalls.Load() != wantPre {
				t.Errorf("handler/pre calls = %d/%d, want %d/%d", calls.Load(), preCalls.Load(), wantCalls, wantPre)
			}
			if got.ReqId != id || got.Data.Code != tt.code || got.Data.Echo != tt.echo {
				t.Errorf("response = %#v, want req_id=%d code=%d echo=%q", got, id, tt.code, tt.echo)
			}
		})
	}

	// Preserve the previously accepted no-payload envelope forms.
	for i, field := range []string{"", `,"data":""`, `,"data":null`} {
		id := len(tests) + i + 1
		before := calls.Load()
		got := exchangeTestWS(t, conn, fmt.Sprintf(`{"handle":"t_ws_validation/Ping","req_id":%d%s}`, id, field))
		if got.ReqId != id || got.Data.Code != codeOK || calls.Load() != before+1 {
			t.Errorf("no-payload form %q: response=%#v, handler calls=%d", field, got, calls.Load()-before)
		}
	}
}

func wsClient(t *testing.T) *websocket.Conn {
	t.Helper()
	r := gin.New()
	addWsListener(r, App)
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return conn
}

func TestWebSocketPayloadCompatibility(t *testing.T) {
	bootQueue(t, 2*time.Second, 10, 1)
	App.Register("t_ws", mapHandler{})
	clearGroup(t, "t_ws")
	conn := wsClient(t)
	// 同一连接连续发送新旧格式与异常消息，校验请求 ID 和后续响应。
	for id, tc := range []struct {
		data any
		code int
		echo string
	}{
		{map[string]any{"echo": "direct"}, codeOK, "direct"},
		{[]byte(`{"echo":"legacy"}`), codeOK, "legacy"},
		{nil, codeOK, ""},
		{"%%%", codeParam, ""},
		{[]byte(`{`), codeParam, ""},
		{123, codeParam, ""},
		{map[string]any{"echo": "after"}, codeOK, "after"},
	} {
		req := map[string]any{"handle": "/t_ws/Hello", "req_id": id, "data": tc.data}
		if err := conn.WriteJSON(req); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			ID   *int `json:"req_id"`
			Data struct {
				Code int
				Echo string
			}
		}
		if err := conn.ReadJSON(&reply); err != nil {
			t.Fatal(err)
		}
		if reply.ID == nil || *reply.ID != id || reply.Data.Code != tc.code || reply.Data.Echo != tc.echo {
			t.Errorf("request %d: got %+v, want code %d echo %q", id, reply, tc.code, tc.echo)
		}
	}
}

type wsProtoTestHandler struct{}

func (wsProtoTestHandler) Echo(value *wrapperspb.StringValue) map[string]any {
	return map[string]any{"code": codeOK, "echo": value.Value}
}

func TestWSProtoPayloadBypassesJSONValidation(t *testing.T) {
	bootQueue(t, time.Second, 10, 1)
	RouteOpt.UseProto = true

	App.Register("t_ws_proto", wsProtoTestHandler{})
	clearGroup(t, "t_ws_proto")
	conn := testWSConnection(t, App)
	data, err := proto.Marshal(wrapperspb.String("hello"))
	if err != nil {
		t.Fatal(err)
	}
	request, err := json.Marshal(map[string]any{"handle": "t_ws_proto/Echo", "req_id": 17, "data": data})
	if err != nil {
		t.Fatal(err)
	}
	got := exchangeTestWS(t, conn, string(request))
	if got.ReqId != 17 || got.Data.Code != codeOK || got.Data.Echo != "hello" {
		t.Fatalf("proto request response = %#v", got)
	}
}

func TestWebSocketProto(t *testing.T) {
	bootQueue(t, time.Second, 2, 1)
	RouteOpt.UseProto = true
	App.Register("message", messageHandler{})
	clearGroup(t, "message")
	conn := wsClient(t)
	raw, err := proto.Marshal(wrapperspb.String("proto"))
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteJSON(map[string]any{"handle": "message/Echo", "data": raw}); err != nil {
		t.Fatal(err)
	}
	var reply map[string]json.RawMessage
	if err := conn.ReadJSON(&reply); err != nil {
		t.Fatal(err)
	}
	if string(reply["data"]) != `"proto"` || reply["req_id"] != nil {
		t.Errorf("unexpected reply: %s", reply)
	}
}
