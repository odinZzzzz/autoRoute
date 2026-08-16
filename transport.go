package autoRoute

import (
	"fmt"
	"strings"
	"time"
)

// 网络传输层公共抽象: 路径解析与耗时统计, HTTP/WebSocket 两个传输层共用。

// parseHandle 解析 "/{handlerName}/{methodName}" 形式的请求地址
func parseHandle(handle string) (handlerName, methodName string, ok bool) {
	parts := strings.Split(strings.TrimPrefix(handle, "/"), "/")
	if len(parts) < 2 {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// logRequest 记录接口耗时, 超过 100ms 输出告警
func logRequest(handlerName, methodName string, start time.Time) {
	dur := time.Since(start)
	if dur > 100*time.Millisecond {
		LogWarn(fmt.Sprintf("接口访问耗时超过100ms /%s/%s 耗时%s", handlerName, methodName, dur))
	}
	LogDebug(fmt.Sprintf("接收到接口/%s/%s 耗时%s", handlerName, methodName, dur))
}
