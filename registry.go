package autoRoute

import (
	"context"
	"fmt"
	"reflect"
	"sync"

	"google.golang.org/protobuf/proto"
)

// AutoHandlerMap 全局路由表, 注册写入与请求读取并发安全
var (
	AutoHandlerMap = make(map[string]map[string]handlerData)
	handlerMapMu   sync.RWMutex
)

// AutoHandler 内置辅助类型, 提供 Suc 等快捷方法
type AutoHandler struct {
	HandlerName string
}

// BaseHandler 预留的定制化路由入口
type BaseHandler struct {
	HandlerName string
}

// handlerData 单个已注册方法的元数据
type handlerData struct {
	Name    string        // 注册的方法名
	Define  reflect.Type  // 结构体指针入参指向的类型(用于 proto 反序列化)
	InType  reflect.Type  // 业务方法第一个入参类型(用于参数适配)
	Handler interface{}   // 持有该方法的 handler 实例
	bound   reflect.Value // 注册时绑定接收者，调用时无需再按名称查找
	HasCtx  bool          // 方法第一个入参（接收者之后）是否为 context.Context
}

// Func 反射调用业务方法,返回第一个返回值
func (h *handlerData) Func(args []reflect.Value) (interface{}, bool) {
	results := h.bound.Call(args)
	if len(results) == 0 {
		return nil, false
	}
	return results[0].Interface(), true
}

// FuncContext 按需在业务入参前注入 context；没有声明 ctx 的旧方法行为不变。
func (h *handlerData) FuncContext(ctx context.Context, args []reflect.Value) (interface{}, bool) {
	if !h.HasCtx {
		return h.Func(args)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	callArgs := make([]reflect.Value, 0, len(args)+1)
	callArgs = append(callArgs, reflect.ValueOf(ctx))
	callArgs = append(callArgs, args...)
	return h.Func(callArgs)
}

// runHandlerPre 执行已捕获的预处理函数；返回 true 表示放行。
func runHandlerPre(handler handlerData, args []reflect.Value) bool {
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

// Register 注册 handler 组, 组名即 URL 第一段, 方法名即第二段
func (a *AutoRoute) Register(group string, handler interface{}) {
	a.registerHandler(group, handler)
}

// registerHandler 反射扫描 handler 的导出方法并注册, 非法签名在注册期直接跳过(快速失败)
func (a *AutoRoute) registerHandler(group string, handler interface{}) map[string]handlerData {
	val := reflect.ValueOf(handler)
	// 校验底层类型，但保留指针的方法集及原始接收者。
	if reflect.Indirect(val).Kind() != reflect.Struct {
		LogWarn(fmt.Sprintf("注册 %s 失败: 仅支持注册 struct 或 struct 指针", group))
		return nil
	}

	result := make(map[string]handlerData)
	LogDebug(fmt.Sprintf("开始注册 %s 到 AutoHandler", group))

	for i := 0; i < val.NumMethod(); i++ {
		method := val.Type().Method(i)
		// 跳过 AutoHandler 上的辅助方法(如 Suc),避免被注册成业务接口
		if isHelperMethod(method.Name) {
			continue
		}
		mType := method.Type
		hData := handlerData{
			Name:    method.Name,
			Handler: handler,
			bound:   val.Method(i),
		}
		if method.Name == "HandlerPre" {
			if !validPreSignature(mType) {
				LogWarn(fmt.Sprintf("跳过 %s.HandlerPre: 签名须为 func(map[string]interface{}) (bool|*bool)", group))
				continue
			}
			hData.InType = mType.In(1)
			result[method.Name] = hData
			LogDebug(fmt.Sprintf("注册 %s 接口 AutoHandler 成功", method.Name))
			continue
		}
		// 业务方法：可选 context.Context 首参（不计入业务入参），之后最多一个业务入参。
		if mType.NumIn() > 3 {
			LogWarn(fmt.Sprintf("跳过 %s.%s: 业务方法最多支持一个入参（context.Context 不计）", group, method.Name))
			continue
		}
		argIndex := 1
		if mType.NumIn() >= 2 && mType.In(1) == contextType {
			hData.HasCtx = true
			argIndex = 2
		}
		if mType.NumIn() > argIndex {
			// 三个入参且第一个不是 context.Context：两个业务入参不支持。
			if !hData.HasCtx && mType.NumIn() == 3 {
				LogWarn(fmt.Sprintf("跳过 %s.%s: 三参方法须为 func(context.Context, 业务入参)", group, method.Name))
				continue
			}
			inType := mType.In(argIndex)
			if !validMethodSignature(group, method.Name, inType) {
				continue
			}
			hData.InType = inType
			if inType.Kind() == reflect.Ptr {
				hData.Define = inType.Elem()
			}
		}
		result[method.Name] = hData
		LogDebug(fmt.Sprintf("注册 %s 接口 AutoHandler 成功", method.Name))
	}

	handlerMapMu.Lock()
	AutoHandlerMap[group] = result
	handlerMapMu.Unlock()
	return result
}

// contextType context.Context 接口的反射类型
var contextType = reflect.TypeOf((*context.Context)(nil)).Elem()

// isHelperMethod 判断方法是否定义在框架自带的 AutoHandler 上
func isHelperMethod(name string) bool {
	t := reflect.TypeOf((*AutoHandler)(nil))
	_, ok := t.MethodByName(name)
	return ok
}

// validMethodSignature 校验业务方法入参类型
func validMethodSignature(group, name string, inType reflect.Type) bool {
	if RouteOpt.UseProto && (inType.Kind() != reflect.Ptr || !inType.Implements(protoMessageType)) {
		LogWarn(fmt.Sprintf("跳过 %s.%s: UseProto 模式下入参 %s 必须是实现 proto.Message 的结构体指针", group, name, inType))
		return false
	}
	switch inType.Kind() {
	case reflect.Map:
		if inType != reflect.TypeOf(map[string]interface{}{}) {
			LogWarn(fmt.Sprintf("跳过 %s.%s: 入参 map 仅支持 map[string]interface{}", group, name))
			return false
		}
		return true
	case reflect.Struct:
		return true
	case reflect.Ptr:
		if inType.Elem().Kind() != reflect.Struct {
			LogWarn(fmt.Sprintf("跳过 %s.%s: 指针入参仅支持结构体指针", group, name))
			return false
		}
		return true
	default:
		LogWarn(fmt.Sprintf("跳过 %s.%s: 不支持的入参类型 %s", group, name, inType))
		return false
	}
}

// validPreSignature 校验 HandlerPre 签名: 入参 map[string]interface{}, 返回值 bool 或 *bool
func validPreSignature(mType reflect.Type) bool {
	if mType.NumIn() != 2 || mType.In(1) != reflect.TypeOf(map[string]interface{}{}) || mType.NumOut() != 1 {
		return false
	}
	outType := mType.Out(0)
	if outType.Kind() == reflect.Bool {
		return true
	}
	return outType.Kind() == reflect.Ptr && outType.Elem().Kind() == reflect.Bool
}

// protoMessageType proto.Message 接口的反射类型
var protoMessageType = reflect.TypeOf((*proto.Message)(nil)).Elem()

// Suc 成功响应包装
func (a *AutoHandler) Suc(data map[string]any) map[string]any {
	return map[string]any{"code": 200, "data": data}
}
