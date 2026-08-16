package autoRoute

import (
	"fmt"
	"reflect"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
)

type handlerData struct {
	Name    string       // 注册的方法名
	Define  reflect.Type // 结构体指针入参指向的类型(用于 proto 反序列化)
	InType  reflect.Type // 业务方法第一个入参类型(用于参数适配)
	Handler interface{}  // 持有该方法的 handler 实例
}

// Func 反射调用业务方法,返回第一个返回值
func (a *handlerData) Func(args []reflect.Value) (interface{}, bool) {
	// 创建结构体实例的反射值
	val := reflect.ValueOf(a.Handler)
	// 调用方法
	resultValues := val.MethodByName(a.Name).Call(args)
	if len(resultValues) == 0 {
		return nil, false
	}
	return resultValues[0].Interface(), true
}

func (a *AutoRoute) registerHandler(group string, handler interface{}) map[string]handlerData {
	// 获取结构体的反射值
	val := reflect.ValueOf(handler)
	// 兼容传入指针
	if val.Kind() == reflect.Ptr {
		val = val.Elem()
	}

	// 如果不是结构体，则返回空 map
	if !val.IsValid() || val.Kind() != reflect.Struct {
		LogWarn(fmt.Sprintf("注册 %s 失败: 仅支持注册 struct 或 struct 指针", group))
		return nil
	}

	result := make(map[string]handlerData)
	LogDebug(fmt.Sprintf("开始注册 %s 到 AutoHandler", group))

	// 遍历结构体的字段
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

// validMethodSignature 校验业务方法入参类型,非法签名在注册期直接跳过(快速失败)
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

func (a *AutoHandler) Suc(data map[string]any) map[string]any {
	return map[string]any{
		"code": 200,
		"data": data,
	}
}

func LogDebug(msg string) {
	if !RouteOpt.Debug {
		return
	}
	fmt.Printf("\033[32m[AutoRoute-Debug]:%s \033[0m\r\n", msg)
}
func LogWarn(msg string) {
	fmt.Printf("\033[33m[AutoRoute-Warn]:%s \033[0m\r\n", msg)
}
func LogErr(msg error) {
	fmt.Printf("\033[31m[AutoRoute-Warn]:%s \033[0m\r\n", msg)
}

// 合并raw 参数 和 query参数
func FormatParam[T any](m map[string]interface{}, s T) T {
	// 获取结构体类型
	structType := reflect.TypeOf(s)
	// 创建结构体实例
	structValue := reflect.New(structType).Elem()

	// 遍历 map 中的键值对
	for key, value := range m {
		// 获取结构体字段 首字母主动大写匹配struct
		field := structValue.FieldByName(Capitalize(key))
		// 如果字段存在且可设置
		if field.IsValid() && field.CanSet() {
			// 获取字段类型
			fieldType := field.Type()
			// 将 interface{} 类型的值转换为字段类型并设置到结构体中

			fieldValue := reflect.ValueOf(value)
			if fieldValue.CanConvert(fieldType) {
				field.Set(fieldValue.Convert(fieldType))
			} else {
				fmt.Printf(" FormatParam 【%s】 err：[%s ] value [%s]format 失败！！\r\n", structType.Name(), Capitalize(key), fieldValue)
			}

		}
	}

	return structValue.Interface().(T)
}

// formatParamInto 将 map 参数按字段名(首字母自动大写)填充到结构体
func formatParamInto(m map[string]interface{}, target reflect.Value) {
	if target.Kind() != reflect.Ptr || target.IsNil() {
		return
	}
	elem := target.Elem()
	if elem.Kind() != reflect.Struct {
		return
	}
	for key, value := range m {
		fieldName := Capitalize(key)
		field := elem.FieldByName(fieldName)
		if !field.IsValid() || !field.CanSet() {
			continue
		}
		fieldValue := reflect.ValueOf(value)
		if fieldValue.IsValid() && fieldValue.Type().ConvertibleTo(field.Type()) {
			field.Set(fieldValue.Convert(field.Type()))
		} else {
			LogWarn(fmt.Sprintf("FormatParam 【%s】 字段 [%s] 值 [%v] 转换失败", elem.Type().Name(), fieldName, value))
		}
	}
}

func Capitalize(s string) string {
	if s == "" {
		return s
	}
	r, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[size:]
}
