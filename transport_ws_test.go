package autoRoute

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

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
