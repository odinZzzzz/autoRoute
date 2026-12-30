package autoRoute

import (
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// RouteMid HTTP 传输层: 解析路径、收集参数、调用核心调度、回写响应
func (a *AutoRoute) RouteMid(c *gin.Context) {
	handlerName, methodName, ok := parseHandle(c.Request.URL.Path)
	if !ok {
		return
	}
	start := time.Now()

	var raw []byte
	if RouteOpt.UseProto {
		// proto 模式下先取原始字节, 再解析 query/form 供预处理使用
		if c.Request.Body != nil {
			raw, _ = io.ReadAll(c.Request.Body)
		}
	}
	merged := mergePara(c, !RouteOpt.UseProto)

	res, _ := a.invokeContext(c.Request.Context(), handlerName, methodName, merged, raw, RouteOpt.UseProto)

	logRequest(handlerName, methodName, start)
	SendMsg(res, c)
}

// SendMsg 以 HTTP 200 + JSON 回写响应
func SendMsg(msg interface{}, c *gin.Context) {
	c.JSON(http.StatusOK, msg)
	c.Abort()
}
