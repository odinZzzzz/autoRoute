package autoRoute

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// mergePara 合并 body(form/json/multipart) 与 query 参数, query 优先级最高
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

// buildArg 根据业务方法入参类型适配请求参数
// 支持 map[string]interface{} / 结构体 / 结构体指针
func buildArg(paramType reflect.Type, merged map[string]any) (reflect.Value, bool) {
	if paramType == nil {
		return reflect.Value{}, false
	}
	switch paramType.Kind() {
	case reflect.Map:
		// 只接受 map[string]interface{}, 其他 map 类型无法安全赋值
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

// FormatParam 将 map 参数按字段名(首字母自动大写)映射到结构体
func FormatParam[T any](m map[string]interface{}, s T) T {
	structType := reflect.TypeOf(s)
	structValue := reflect.New(structType).Elem()
	for key, value := range m {
		field := structValue.FieldByName(Capitalize(key))
		if field.IsValid() && field.CanSet() {
			fieldType := field.Type()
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

// Capitalize 首字母大写, 用于 query 小写键名匹配结构体大写字段
func Capitalize(s string) string {
	if s == "" {
		return s
	}
	r, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[size:]
}
