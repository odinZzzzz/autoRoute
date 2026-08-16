package autoRoute

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/odinZzzzz/autoRoute/tool"
	"google.golang.org/protobuf/proto"
)

// 业务响应统一错误码
const (
	codeOK       = 200
	codeParam    = 401 // 参数解析失败
	codeReject   = 400 // 预处理拦截
	codeNotFound = 404 // 接口不存在
	codeInternal = 500 // 业务方法 panic
	codeBusy     = 886 // 请求队列已满
	codeTimeout  = 888 // 接口超时
)

// RouteMid 拦截所有 HTTP 请求的中间件,路由规则 /{handlerName}/{methodName}
func (a *AutoRoute) RouteMid(c *gin.Context) {
	parts := strings.Split(strings.TrimPrefix(c.Request.URL.Path, "/"), "/")
	if len(parts) < 2 {
		return
	}
	handlerName, methodName := parts[0], parts[1]
	sTime := time.Now()

	var raw []byte
	if RouteOpt.UseProto {
		// proto 模式下先取原始字节,再解析 query/form 供预处理使用
		if c.Request.Body != nil {
			raw, _ = io.ReadAll(c.Request.Body)
		}
	}
	merged := mergePara(c, !RouteOpt.UseProto)

	res, _ := a.invoke(handlerName, methodName, merged, raw, RouteOpt.UseProto)

	dur := time.Since(sTime)
	if dur > 100*time.Millisecond {
		LogWarn(fmt.Sprintf("接口访问耗时超过100ms /%s/%s 耗时%s", handlerName, methodName, dur))
	}
	LogDebug(fmt.Sprintf("接收到接口/%s/%s 耗时%s", handlerName, methodName, dur))
	SendMsg(res, c)
}

type wsParam struct {
	Handle string `json:"handle,omitempty"`
	ReqId  int    `json:"req_id,omitempty"`
	Data   []byte `json:"data,omitempty"`
}

// RouteWSMid 处理 WebSocket 业务消息,消息格式见 docs/DESIGN.md
func (a *AutoRoute) RouteWSMid(conn *websocket.Conn, msgType int, p []byte) {
	var param wsParam
	if err := json.Unmarshal(p, &param); err != nil {
		errMsg := fmt.Sprintf("WS 参数格式化失败: %v", err)
		LogWarn(errMsg)
		SendWSMsg(conn, websocket.TextMessage, errResp(codeParam, errMsg), param)
		return
	}

	parts := strings.Split(strings.TrimPrefix(param.Handle, "/"), "/")
	if len(parts) < 2 {
		SendWSMsg(conn, websocket.TextMessage, errResp(codeNotFound, "接口不存在"), param)
		return
	}
	handlerName, methodName := parts[0], parts[1]
	sTime := time.Now()

	var merged map[string]any
	if !RouteOpt.UseProto {
		merged = make(map[string]any)
		_ = json.Unmarshal(param.Data, &merged)
	}

	res, _ := a.invoke(handlerName, methodName, merged, param.Data, RouteOpt.UseProto)

	dur := time.Since(sTime)
	if dur > 100*time.Millisecond {
		LogWarn(fmt.Sprintf("接口访问耗时超过100ms /%s/%s 耗时%s", handlerName, methodName, dur))
	}
	LogDebug(fmt.Sprintf("接收到接口/%s/%s 耗时%s", handlerName, methodName, dur))
	SendWSMsg(conn, websocket.TextMessage, res, param)
}

type wsRepose struct {
	ReqId int `json:"req_id,omitempty"`
	Data  any `json:"data,omitempty"`
}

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

// invoke 统一执行入口: 预处理 -> 参数构造 -> 入队 -> 等待结果
// 返回 (业务结果, 错误码); 错误码为 codeOK 时 result 即为业务返回值
func (a *AutoRoute) invoke(handlerName, methodName string, merged map[string]any, raw []byte, useProto bool) (interface{}, int) {
	handlerMap := AutoHandlerMap[handlerName]
	method, ok := handlerMap[methodName]
	// HandlerPre 是预处理函数,不允许被外部直接调用
	if !ok || methodName == "HandlerPre" {
		return errResp(codeNotFound, "接口不存在"), codeNotFound
	}

	// 预处理: 存在 HandlerPre 且返回 false 时拒绝访问
	if !a.RunHandlerPre(handlerName, []reflect.Value{reflect.ValueOf(merged)}) {
		return errResp(codeReject, "接口拒绝访问"), codeReject
	}

	// 构造业务入参
	var args []reflect.Value
	if useProto {
		if method.Define == nil {
			return errResp(codeParam, "接口未定义 proto 结构体"), codeParam
		}
		newData := reflect.New(method.Define)
		msg, ok := newData.Interface().(proto.Message)
		if !ok {
			return errResp(codeParam, "接口入参未实现 proto.Message"), codeParam
		}
		if err := proto.Unmarshal(raw, msg); err != nil {
			LogWarn(fmt.Sprintf("proto 反序列化失败 %s/%s: %v", handlerName, methodName, err))
			return errResp(codeParam, "序列化参数错误"), codeParam
		}
		args = []reflect.Value{newData}
	} else if method.InType == nil {
		// 支持无入参接口
		args = []reflect.Value{}
	} else {
		arg, ok := buildArg(method.InType, merged)
		if !ok {
			return errResp(codeParam, "参数格式错误"), codeParam
		}
		args = []reflect.Value{arg}
	}

	req := &tool.ReqData{
		Open:        true,
		HandlerName: handlerName,
		MethodName:  methodName,
		Param:       args,
		ResultChan:  make(chan interface{}, 1),
	}
	if busy := a.QueueMid(req); busy != nil {
		return busy, codeBusy
	}

	// 等待队列消费协程回写结果,超时返回 code=888
	ctx, cancel := context.WithTimeout(context.Background(), RouteOpt.Timeout)
	defer cancel()
	select {
	case res := <-req.ResultChan:
		return res, codeOK
	case <-ctx.Done():
		LogDebug(fmt.Sprintf("接口 %s/%s 超时, 返回繁忙提示", handlerName, methodName))
		return errResp(codeTimeout, "接口繁忙,请重试"), codeTimeout
	}
}

// buildArg 根据业务方法入参类型适配请求参数
// 支持 map[string]interface{} / 结构体 / 结构体指针
func buildArg(paramType reflect.Type, merged map[string]any) (reflect.Value, bool) {
	if paramType == nil {
		return reflect.Value{}, false
	}
	switch paramType.Kind() {
	case reflect.Map:
		// 只接受 map[string]interface{},其他 map 类型无法安全赋值
		if paramType != reflect.TypeOf(map[string]interface{}{}) {
			return reflect.Value{}, false
		}
		return reflect.ValueOf(merged), true
	case reflect.Struct:
		target := reflect.New(paramType)
		formatParamInto(merged, target)
		return target.Elem(), true
	case reflect.Ptr:
		if paramType.Elem().Kind() == reflect.Struct {
			target := reflect.New(paramType.Elem())
			formatParamInto(merged, target)
			return target, true
		}
	}
	return reflect.Value{}, false
}

// RunHandlerPre 预处理函数 true 则通过, false 则拦截接口
func (a *AutoRoute) RunHandlerPre(handlerName string, args []reflect.Value) bool {
	handlerMap := AutoHandlerMap[handlerName]
	if handler, ok := handlerMap["HandlerPre"]; ok {
		res, ok := handler.Func(args)
		if !ok {
			return false
		}
		// 兼容返回 bool 或 *bool 的预处理函数
		v := reflect.ValueOf(res)
		if v.Kind() == reflect.Bool {
			return v.Bool()
		}
		if v.Kind() == reflect.Ptr && !v.IsNil() && v.Elem().Kind() == reflect.Bool {
			return v.Elem().Bool()
		}
		return false
	}
	return true
}

// 定制化路由  通过 handler 结构体匹配到接口
type BaseHandler struct {
	HandlerName string
}

func SendMsg(msg interface{}, c *gin.Context) {
	c.JSON(http.StatusOK, msg)
	c.Abort()
}

// QueueMid 将请求投递到全局队列, 队列满时返回 code=886
func (a *AutoRoute) QueueMid(req *tool.ReqData) interface{} {
	if reqChannel == nil {
		return errResp(codeInternal, "服务未启动")
	}
	select {
	case reqChannel <- req:
		return nil
	default:
		return errResp(codeBusy, "接口队列繁忙,稍后重试")
	}
}

// mergePara 合并 body(form/json) 与 query 参数, query 优先级最高
func mergePara(c *gin.Context, readBody bool) map[string]interface{} {
	merged := make(map[string]interface{})
	contentType := c.ContentType()
	if strings.Contains(contentType, "multipart/form-data") {
		_ = c.Request.ParseMultipartForm(32 << 20)
	} else {
		_ = c.Request.ParseForm()
	}
	for key, values := range c.Request.PostForm {
		merged[key] = values[0]
	}
	if readBody && c.Request.Body != nil && strings.Contains(contentType, "application/json") {
		var body map[string]interface{}
		if err := json.NewDecoder(c.Request.Body).Decode(&body); err == nil {
			for key, value := range body {
				merged[key] = value
			}
		}
	}
	for key, values := range c.Request.URL.Query() {
		merged[key] = values[0]
	}
	return merged
}

// errResp 构造统一错误响应
func errResp(code int, msg string) map[string]any {
	return map[string]any{"code": code, "msg": msg}
}
