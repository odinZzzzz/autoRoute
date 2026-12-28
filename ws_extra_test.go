package autoRoute

import (
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestWebSocketInvalidMessageAndHandle(t *testing.T) {
	bootQueue(t, 2*time.Second, 10, 1)
	App.Register("t_ws_err", mapHandler{})
	clearGroup(t, "t_ws_err")
	conn := wsClient(t)

	// 非 JSON 文本 → 401 并继续可用
	if err := conn.WriteMessage(websocket.TextMessage, []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	var reply1 struct {
		Data map[string]any `json:"data"`
	}
	if err := conn.ReadJSON(&reply1); err != nil {
		t.Fatal(err)
	}
	if reply1.Data["code"] != float64(codeParam) {
		t.Errorf("非法 JSON 应回 codeParam: %v", reply1.Data)
	}

	// handle 缺少 "/" → 404，且 req_id 原样带回
	if err := conn.WriteJSON(map[string]any{"handle": "noslash", "req_id": 7}); err != nil {
		t.Fatal(err)
	}
	var reply2 struct {
		ReqID *int           `json:"req_id"`
		Data  map[string]any `json:"data"`
	}
	if err := conn.ReadJSON(&reply2); err != nil {
		t.Fatal(err)
	}
	if reply2.ReqID == nil || *reply2.ReqID != 7 {
		t.Errorf("req_id 应原样带回: %v", reply2.ReqID)
	}
	if reply2.Data["code"] != float64(codeNotFound) {
		t.Errorf("无效 handle 应回 codeNotFound: %v", reply2.Data)
	}

	// 同一连接后续仍可用
	if err := conn.WriteJSON(map[string]any{"handle": "/t_ws_err/Hello", "req_id": 8, "data": map[string]any{"echo": "ok"}}); err != nil {
		t.Fatal(err)
	}
	var reply3 struct {
		ReqID *int `json:"req_id"`
		Data  struct {
			Code int
			Echo string
		} `json:"data"`
	}
	if err := conn.ReadJSON(&reply3); err != nil {
		t.Fatal(err)
	}
	if reply3.ReqID == nil || *reply3.ReqID != 8 || reply3.Data.Code != codeOK || reply3.Data.Echo != "ok" {
		t.Errorf("后续正常请求失败: %+v", reply3)
	}
}

func TestSendWSMsgErrors(t *testing.T) {
	bootQueue(t, time.Second, 2, 1)

	// 不可 JSON 序列化的值（chan）→ marshal 失败分支
	conn := wsClient(t)
	SendWSMsg(conn, websocket.TextMessage, make(chan int), wsParam{})

	// 已关闭连接 → WriteMessage 失败分支
	c2 := wsClient(t)
	_ = c2.Close()
	SendWSMsg(c2, websocket.TextMessage, map[string]any{"ok": true}, wsParam{})
}
