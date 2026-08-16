package autoRoute

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/gorilla/websocket"
)

// wsParam WebSocket 业务消息格式
type wsParam struct {
	Handle string `json:"handle,omitempty"`
	ReqId  int    `json:"req_id,omitempty"`
	Data   []byte `json:"data,omitempty"`
}

// wsRepose WebSocket 响应格式
type wsRepose struct {
	ReqId int `json:"req_id,omitempty"`
	Data  any `json:"data,omitempty"`
}

// RouteWSMid WebSocket 传输层: 解析消息、调用核心调度、回写响应
func (a *AutoRoute) RouteWSMid(conn *websocket.Conn, msgType int, p []byte) {
	var param wsParam
	if err := json.Unmarshal(p, &param); err != nil {
		errMsg := fmt.Sprintf("WS 参数格式化失败: %v", err)
		LogWarn(errMsg)
		SendWSMsg(conn, websocket.TextMessage, errResp(codeParam, errMsg), param)
		return
	}

	handlerName, methodName, ok := parseHandle(param.Handle)
	if !ok {
		SendWSMsg(conn, websocket.TextMessage, errResp(codeNotFound, "接口不存在"), param)
		return
	}
	start := time.Now()

	var merged map[string]any
	if !RouteOpt.UseProto {
		merged = make(map[string]any)
		_ = json.Unmarshal(param.Data, &merged)
	}

	res, _ := a.invoke(handlerName, methodName, merged, param.Data, RouteOpt.UseProto)

	logRequest(handlerName, methodName, start)
	SendWSMsg(conn, websocket.TextMessage, res, param)
}

// SendWSMsg 序列化并回写 WebSocket 响应
func SendWSMsg(conn *websocket.Conn, messageType int, res interface{}, param wsParam) {
	resData, err := json.Marshal(wsRepose{
		ReqId: param.ReqId,
		Data:  res,
	})
	if err != nil {
		LogErr(err)
		return
	}
	if err := conn.WriteMessage(messageType, resData); err != nil {
		LogErr(err)
	}
}
