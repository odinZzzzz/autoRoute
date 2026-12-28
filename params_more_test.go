package autoRoute

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func newGinCtx(req *http.Request) *gin.Context {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req
	return c
}

func TestMergeParaBranches(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// JSON body + query：query 优先级最高
	req := httptest.NewRequest(http.MethodPost, "/x?a=query&b=q2", strings.NewReader(`{"a":"json","c":"cv","n":3}`))
	req.Header.Set("Content-Type", "application/json")
	merged := mergePara(newGinCtx(req), true)
	if merged["a"] != "query" || merged["b"] != "q2" || merged["c"] != "cv" {
		t.Errorf("JSON+query merge: %v", merged)
	}
	if v, ok := merged["n"].(float64); !ok || v != 3 {
		t.Errorf("JSON 数字应保留: %v", merged["n"])
	}

	// 表单 urlencoded
	req2 := httptest.NewRequest(http.MethodPost, "/x?z=qz", strings.NewReader("x=1&y=2"))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	m2 := mergePara(newGinCtx(req2), true)
	if m2["x"] != "1" || m2["y"] != "2" || m2["z"] != "qz" {
		t.Errorf("form merge: %v", m2)
	}

	// multipart
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormField("k")
	_, _ = fw.Write([]byte("v"))
	_ = mw.Close()
	req3 := httptest.NewRequest(http.MethodPost, "/x", &buf)
	req3.Header.Set("Content-Type", mw.FormDataContentType())
	m3 := mergePara(newGinCtx(req3), true)
	if m3["k"] != "v" {
		t.Errorf("multipart merge: %v", m3)
	}

	// readBody=false：不解析 JSON body（只取 query/form）
	req4 := httptest.NewRequest(http.MethodPost, "/x?q=1", strings.NewReader(`{"c":"cv"}`))
	req4.Header.Set("Content-Type", "application/json")
	m4 := mergePara(newGinCtx(req4), false)
	if _, ok := m4["c"]; ok {
		t.Errorf("readBody=false 不应读 JSON body: %v", m4)
	}
	if m4["q"] != "1" {
		t.Errorf("query 仍应保留: %v", m4)
	}

	// 非法 JSON → 忽略 body 不 panic
	req5 := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader("{bad"))
	req5.Header.Set("Content-Type", "application/json")
	if m5 := mergePara(newGinCtx(req5), true); len(m5) != 0 {
		t.Errorf("非法 JSON 应得到空 map: %v", m5)
	}
}

func TestBuildArgVariants(t *testing.T) {
	if _, ok := buildArg(nil, map[string]any{}); ok {
		t.Error("nil 类型应返回 false")
	}
	v, ok := buildArg(reflect.TypeOf(map[string]any{}), map[string]any{"a": 1})
	if !ok || v.Interface().(map[string]any)["a"] != 1 {
		t.Errorf("map[string]any: %v %v", v, ok)
	}
	if _, ok := buildArg(reflect.TypeOf(map[string]string{}), map[string]any{}); ok {
		t.Error("非 map[string]any 应拒绝")
	}
	type s struct{ A string }
	v, ok = buildArg(reflect.TypeOf(s{}), map[string]any{"a": "hello"})
	if !ok || v.Interface().(s).A != "hello" {
		t.Errorf("struct: %v %v", v, ok)
	}
	v, ok = buildArg(reflect.TypeOf(&s{}), map[string]any{"a": "x"})
	if !ok || v.Interface().(*s).A != "x" {
		t.Errorf("struct 指针: %v %v", v, ok)
	}
	if _, ok := buildArg(reflect.TypeOf((*int)(nil)), map[string]any{}); ok {
		t.Error("非结构体指针应拒绝")
	}
}

func TestFormatParamAndCapitalize(t *testing.T) {
	type dst struct {
		A string
		B int
	}
	got := FormatParam(map[string]interface{}{"a": "hello", "b": 7}, dst{})
	if got.A != "hello" || got.B != 7 {
		t.Errorf("FormatParam=%+v", got)
	}
	// 类型不可转换 → 打印提示但不 panic
	_ = FormatParam(map[string]interface{}{"a": []int{1}}, dst{})

	if Capitalize("") != "" {
		t.Error("空串应原样返回")
	}
	if Capitalize("abc") != "Abc" {
		t.Errorf("Capitalize(abc)=%q", Capitalize("abc"))
	}
	if Capitalize("中文") != "中文" {
		t.Errorf("Capitalize(中文)=%q", Capitalize("中文"))
	}
}

func TestAutoHandlerSuc(t *testing.T) {
	h := &AutoHandler{}
	out := h.Suc(map[string]any{"x": 1})
	if out["code"] != 200 {
		t.Errorf("code=%v", out["code"])
	}
	data, _ := out["data"].(map[string]any)
	if data["x"] != 1 {
		t.Errorf("data=%v", out["data"])
	}
}

func TestLogHelpers(t *testing.T) {
	prev := RouteOpt
	t.Cleanup(func() { RouteOpt = prev })
	RouteOpt.Debug = true
	LogDebug("debug-msg")
	LogWarn("warn-msg")
	LogErr(errors.New("err-msg"))
}
