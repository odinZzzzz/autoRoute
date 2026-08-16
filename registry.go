package autoRoute

import (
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
	Name    string       // 注册的方法名
	Define  reflect.Type // 结构体指针入参指向的类型(用于 proto 反序列化)
	InType  reflect.Type // 业务方法第一个入参类型(用于参数适配)
	Handler interface{}  // 持有该方法的 handler 实例
}

// Func 反射调用业务方法,返回第一个返回值
func (h *handlerData) Func(args []reflect.Value) (interface{}, bool) {
	results := reflect.ValueOf(h.Handler).MethodByName(h.Name).Call(args)
	if len(results) == 0 {
		return nil, false
	}
	return results[0].Interface(), true
}

// Register 注册 handler 组, 组名即 URL 第一段, 方法名即第二段
func (a *AutoRoute) Register(group string, handler interface{}) {
	a.registerHandler(group, handler)
}

// registerHandler 反射扫描 handler 的导出方法并注册, 非法签名在注册期直接跳过(快速失败)
func (a *AutoRoute) registerHandler(group string, handler interface{}) map[string]handlerData {
	val := reflect.ValueOf(handler)
	// 兼容传入指针
	if val.Kind() == reflect.Ptr {
		val = val.Elem()
	}
	if !val.IsValid() || val.Kind() != reflect.Struct {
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
		if mType.NumIn() > 2 {
			LogWarn(fmt.Sprintf("跳过 %s.%s: 业务方法最多支持一个入参", group, method.Name))
			continue
		}
		hData := handlerData{
			Name:    method.Name,
			Handler: handler,
		}
		if mType.NumIn() == 2 {
			inType := mType.In(1)
			if method.Name == "HandlerPre" {
				if !validPreSignature(mType) {
					LogWarn(fmt.Sprintf("跳过 %s.HandlerPre: 签名须为 func(map[string]interface{}) (bool|*bool)", group))
					continue
				}
			} else if !validMethodSignature(group, method.Name, inType) {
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

// isHelperMethod 判断方法是否定义在框架自带的 AutoHandler 上
func isHelperMethod(name string) bool {
	t := reflect.TypeOf(AutoHandler{})
	_, ok := t.MethodByName(name)
	return ok
}

// validMethodSignature 校验业务方法入参类型
func validMethodSignature(group, name string, inType reflect.Type) bool {
	switch inType.Kind() {
	case reflect.Map:
		if inType != reflect.TypeOf(map[string]interface{}{}) {
			LogWarn(fmt.Sprintf("跳过 %s.%s: 入参 map 仅支持 map[string]interface{}", group, name))
			return false
		}
		return true
	case reflect.Struct:
		if RouteOpt.UseProto {
			LogWarn(fmt.Sprintf("跳过 %s.%s: UseProto 模式下入参须为 *struct(proto.Message)", group, name))
			return false
		}
		return true
	case reflect.Ptr:
		if inType.Elem().Kind() != reflect.Struct {
			LogWarn(fmt.Sprintf("跳过 %s.%s: 指针入参仅支持结构体指针", group, name))
			return false
		}
		if RouteOpt.UseProto && !inType.Elem().Implements(protoMessageType) {
			LogWarn(fmt.Sprintf("跳过 %s.%s: UseProto 模式下入参 %s 必须实现 proto.Message", group, name, inType))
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
	inType := mType.In(1)
	if inType.Kind() != reflect.Map || inType != reflect.TypeOf(map[string]interface{}{}) {
		return false
	}
	if mType.NumOut() != 1 {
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
