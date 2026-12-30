package autoRoute

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/gorilla/websocket"
)

// wsParam WebSocket 业务消息格式
type wsParam struct {
	Handle string          `json:"handle,omitempty"`
	ReqId  *int            `json:"req_id,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// wsResponse 保留显式的 req_id: 0，未传 ID 时省略该字段。
type wsResponse struct {
	ReqId *int `json:"req_id,omitempty"`
	Data  any  `json:"data,omitempty"`
}

// 普通请求直接传 JSON 对象，也兼容旧客户端把 JSON 字节编码成 Base64 字符串。
// Protobuf 字节保持原样，交由 invoke 按方法类型解码。
func decodeWSData(data json.RawMessage, useProto bool) (map[string]any, []byte, error) {
	// 外层省略或 null 表示无参数；非空 Base64 载荷解出的 null 不是对象。
	if len(data) == 0 || string(data) == "null" {
		return make(map[string]any), nil, nil
	}
	if useProto || data[0] == '"' {
		var raw []byte
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, nil, err
		}
		if useProto {
			return make(map[string]any), raw, nil
		}
		data = raw
	}
	params := make(map[string]any)
	if len(data) > 0 {
		if err := json.Unmarshal(data, &params); err != nil {
			return nil, nil, err
		}
	}
	if params == nil {
		return nil, nil, fmt.Errorf("WS data 必须编码 JSON 对象")
	}
	return params, nil, nil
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

	merged, raw, err := decodeWSData(param.Data, RouteOpt.UseProto)
	if err != nil {
		LogWarn("WS 参数格式错误")
		SendWSMsg(conn, websocket.TextMessage, errResp(codeParam, "参数格式错误"), param)
		return
	}

	res, _ := a.invoke(handlerName, methodName, merged, raw, RouteOpt.UseProto)

	logRequest(handlerName, methodName, start)
	SendWSMsg(conn, websocket.TextMessage, res, param)
}

// SendWSMsg 序列化并回写 WebSocket 响应
func SendWSMsg(conn *websocket.Conn, messageType int, res interface{}, param wsParam) {
	resData, err := json.Marshal(wsResponse{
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
