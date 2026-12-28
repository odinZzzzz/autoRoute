package autoRoute

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestFormatParamIntoEarlyReturns(t *testing.T) {
	// 无效 Value → Kind != Ptr → 早退
	formatParamInto(map[string]interface{}{"a": 1}, reflect.Value{})
	// nil 指针 → 早退
	formatParamInto(map[string]interface{}{"a": 1}, reflect.ValueOf((*struct{ A string })(nil)))
	// 非结构体的指针 → elem.Kind != Struct → 早退
	n := 5
	formatParamInto(map[string]interface{}{"a": 1}, reflect.ValueOf(&n))
	// 字段值不可转换 → LogWarn 分支（不 panic，字段保持零值）
	type s struct{ A string }
	v := &s{}
	formatParamInto(map[string]interface{}{"a": []int{1}}, reflect.ValueOf(v))
	if v.A != "" {
		t.Errorf("不可转换的值不应写入字段: %q", v.A)
	}
}

func TestRouteMidInvalidPathAndProtoBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prev := RouteOpt
	t.Cleanup(func() { RouteOpt = prev })

	// 路径缺 "/" → parseHandle 失败 → 直接 return，不写响应
	RouteOpt = RouteOption{}
	a := &AutoRoute{}
	c := newGinCtx(httptest.NewRequest(http.MethodGet, "/noslash", nil))
	a.RouteMid(c)

	// UseProto：读取原始 body 后调用 invoke（handler 不存在 → 404 信封正常写回）
	RouteOpt = RouteOption{UseProto: true}
	req := httptest.NewRequest(http.MethodPost, "/p/M", strings.NewReader("rawbytes"))
	a.RouteMid(newGinCtx(req))

	// UseProto 且 Body == nil → 跳过读取
	req2 := httptest.NewRequest(http.MethodPost, "/p/M", nil)
	req2.Body = nil
	a.RouteMid(newGinCtx(req2))
}

func TestWsUpgradeFailureReturns500(t *testing.T) {
	bootQueue(t, time.Second, 2, 1)
	r := gin.New()
	addWsListener(r, App)
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)

	// 非 Upgrade 请求 → upgrader 失败：gorilla 已先写 400（默认错误响应），
	// 后续的 c.JSON(500) 不再改状态码
	resp, err := http.Get(server.URL + "/ws")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status=%d want 400（gorilla upgrader 默认错误响应）", resp.StatusCode)
	}
}
