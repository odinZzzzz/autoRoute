<div align="center">
<br/>
<br/>
  <h1 align="center">
    AutoRoute
  </h1>
  <p align="center">
    Gin 框架的自动路由中间件 —— 极速创建 · 极速开发
  </p>
</div>

## 特性

- 注册一个 `struct` 即自动暴露一组接口，路由规则 `/{handler}/{method}`
- 参数自动适配：`map` / 结构体 / 结构体指针，query、form、JSON body 自动合并
- 内置统一请求队列、超时保护、预处理拦截（`HandlerPre`）
- 兼容 WebSocket 长连接，与 HTTP 共用同一套调度逻辑
- 支持 proto 动态反序列化
- 统一错误码：404 / 400 / 401 / 886 / 888 / 500

> 详细设计与请求链路见 [设计文档](docs/DESIGN.md)

## 快速开始

```go
package main

import "github.com/odinZzzzz/autoRoute"

func main() {
	autoRoute.StartServer(autoRoute.StartOption{
		Port: 8080,
		InitHandler: func(r *autoRoute.AutoRoute) {
			r.Register("game", gameHandler{AutoHandler: autoRoute.AutoHandler{}})
		},
		Option: autoRoute.RouteOption{
			Debug: true,
		},
	})
}

type gameHandler struct {
	autoRoute.AutoHandler
}

// 接口预处理：token 校验失败则整体拦截
func (c gameHandler) HandlerPre(msg map[string]interface{}) bool {
	return msg["token"] == "12306"
}

// query 参数 a 会自动匹配到大写 A 的 struct 属性
func (c gameHandler) Login(msg *loginDefine) interface{} {
	return c.Suc(map[string]any{
		"uid":  10000001,
		"msg":  msg.A,
	})
}

type loginDefine struct {
	A string
}
```

```bash
go run ./cmd/test   # 或直接运行你的 main.go
```

访问 `http://127.0.0.1:8080/game/Login?token=12306&a=hello` 即可命中 `Login`。

## 配置项

```go
type RouteOption struct {
	Debug    bool          // Debug 详细日志（默认 false）
	UseProto bool          // 接口接参使用 protoBuf
	Timeout  time.Duration // 接口超时（默认 8s）
	QueueSize int          // 请求队列容量（默认 10）
	WorkerNum int          // 队列消费协程数（默认 CPU 核数）
}
```

## 错误码

| code | 含义 |
| --- | --- |
| 200 | 成功 |
| 400 | 预处理拦截 |
| 401 | 参数解析失败 |
| 404 | 接口不存在 |
| 500 | 业务方法 panic |
| 886 | 队列繁忙，请稍后重试 |
| 888 | 接口超时 |

## WebSocket

连接 `ws://127.0.0.1:8080/ws`，发送：

```json
{ "handle": "game/Login", "req_id": 1, "data": { "token": "12306", "a": "hello" } }
```

响应会原样带回 `req_id`。
