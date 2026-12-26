<div align="center">
<br/>
<br/>
  <h1 align="center">AutoRoute</h1>
  <p align="center">Go / Gin 自动路由与 HTTP、WebSocket 请求调度</p>
  <p align="center">Reflection-based HTTP and WebSocket routing for Go and Gin</p>
  <p>
    <a href="#快速开始">快速开始</a> ·
    <a href="#目录结构">目录结构</a> ·
    <a href="#api-概览">API 概览</a> ·
    <a href="docs/DESIGN.md">设计文档</a> ·
    <a href="#示例">示例</a>
  </p>
</div>

## 项目简介

AutoRoute 是一个基于 [Gin](https://github.com/gin-gonic/gin) 的 Go 自动路由库：通过反射将注册的 handler 方法映射为 HTTP / WebSocket 接口，共用参数适配、请求队列、预处理和结果等待逻辑。适合需要减少重复路由代码的小型 API、内部工具和服务端原型。

**English summary:** AutoRoute is a Go/Gin library for reflection-based automatic routing. Register a handler group once to expose supported methods through HTTP and WebSocket, with parameter binding, a shared bounded request queue, a pre-handler hook, and a result-wait timeout. It is intended for lightweight API development and prototypes, not a durable job queue or an authentication framework.

- **自动路由（Automatic routing）：**注册 `struct` 或结构体指针，以 `/{handlerGroup}/{methodName}` 访问符合签名要求的导出方法。
- **参数适配（Parameter binding）：**支持无入参、`map`、结构体和结构体指针；HTTP query、form、JSON、multipart 文本参数自动合并。
- **双协议（HTTP & WebSocket）：**HTTP 路由与 `/ws` 消息共享同一调度器；WebSocket 使用 Base64 编码的 `data` 字段。
- **请求调度（Bounded queue）：**队列满返回业务码 `886`；请求入队后等待超时返回 `888`，并不取消业务方法。
- **预处理（HandlerPre）：**可注册预处理检查，返回 false 时拒绝请求；仍需业务方自行实现实际鉴权。

## 快速开始

本项目 `go.mod` 声明 Go 1.22.1。克隆仓库后使用 [examples/basic](examples/basic/main.go) 运行自带示例：

```bash
git clone https://github.com/odinZzzzz/autoRoute.git
cd autoRoute
go run ./examples/basic
```

在另一个终端请求：

```bash
curl 'http://127.0.0.1:8080/demo/Test?a=hello'
```

该示例注册了 `demo/Test`，返回 JSON 中的业务码为 `200`，`data.msg1` 为 `hello`。WebSocket 调用见 [WebSocket 示例](#websocket)。

### 自定义 handler（Custom handler）

在自己的 Go 模块中导入 `github.com/odinZzzzz/autoRoute`，注册业务 handler。例如：

```go
package main

import "github.com/odinZzzzz/autoRoute"

func main() {
	autoRoute.StartServer(autoRoute.StartOption{
		Port: 8080,
		InitHandler: func(r *autoRoute.AutoRoute) {
			r.Register("game", gameHandler{AutoHandler: autoRoute.AutoHandler{}})
		},
		Option: autoRoute.RouteOption{Debug: true},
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
	return c.Suc(map[string]any{"uid": 10000001, "msg": msg.A})
}

type loginDefine struct {
	A string
}
```

将上述代码保存为自己的 Go 程序运行后，访问 `http://127.0.0.1:8080/game/Login?token=12306&a=hello`。它并非仓库自带的 `examples/basic`；示例 token 仅用于演示，不适合作为真实鉴权方案。

## 适用场景与边界 / Use cases and limitations

| 问题 / Question | 说明 / Answer |
| --- | --- |
| 如何减少 Gin 重复路由注册？ / How can I reduce repetitive Gin routing code? | 一次注册 handler 组，HTTP 和 WebSocket 共用已注册的方法；只暴露预期的导出方法。 / Register once and share supported methods across both transports; expose only intended methods. |
| 能否用同一服务处理 HTTP 和 WebSocket？ / Can I reuse HTTP and WS handlers? | HTTP 按路径调度，WebSocket 按 `handle` 调度，二者共享全局有界队列。 / Yes: both use one bounded queue. |
| 队列满与超时有什么区别？ / Queue full vs timeout? | `886`：未入队；`888`：等待结果超时，业务仍可能执行。 / Not admitted vs. admitted but no result before the deadline; execution may still occur. |
| 能否替代持久任务队列或鉴权框架？ / Durable job queue or auth? | 不能。队列在进程内，超时不取消 handler；鉴权和幂等需另行设计。 / No: in-process queue, no timeout cancellation, and application-owned authentication and idempotency. |

For side-effecting operations, treat a timeout after admission as an unknown execution outcome rather than proof of failure. Use application-level reconciliation or idempotency where appropriate; AutoRoute does not implement those safeguards for you.

## 目录结构

```text
autoRoute/
├── config.go          运行配置 RouteOption 与默认值
├── server.go          启动流程、全局实例、WebSocket 入口
├── registry.go        路由表、反射注册与签名校验
├── dispatcher.go      核心调度：请求队列、消费协程、invoke
├── transport.go       网络层公共抽象（路径解析、耗时统计）
├── transport_http.go  HTTP 传输层
├── transport_ws.go    WebSocket 传输层
├── params.go          参数合并与结构体映射
├── response.go        统一错误码与响应构造
├── log.go             日志工具
├── tool/              通用工具包（ReqData、线程安全队列、元数据）
├── examples/          可运行示例
├── docs/DESIGN.md     设计文档
└── autoRoute_test.go  单元测试
```

## API 概览

| API | 说明 |
| --- | --- |
| `StartServer(StartOption)` | 启动 HTTP/WS 服务，阻塞运行 |
| `(*AutoRoute).Register(group, handler)` | 注册 handler 组，自动暴露其导出方法 |
| `(*AutoRoute).FncCall(*tool.ReqData)` | 按 ReqData 直接执行业务方法 |
| `(*AutoRoute).QueueMid(*tool.ReqData)` | 投递请求到全局队列（满则返回 886） |
| `(*AutoHandler).Suc(data)` | 包装成功响应 `{code:200, data}` |
| `FormatParam(map, struct)` | 手动把 map 映射到结构体 |

## 配置项

```go
type RouteOption struct {
	Debug     bool          // Debug 详细日志（默认 false）
	UseProto  bool          // 接口接参使用 protoBuf
	Timeout   time.Duration // 接口超时（默认 8s）
	QueueSize int           // 请求队列容量（默认 10）
	WorkerNum int           // 队列消费协程数（默认 CPU 核数）
}
```

## 错误码

以下为 JSON 响应中的业务码，不是 HTTP 状态码；HTTP 调度响应使用 HTTP 200。

| code | 含义 |
| --- | --- |
| 200 | 成功 |
| 400 | 预处理拦截 |
| 401 | 参数解析失败 |
| 404 | 接口不存在 |
| 500 | 业务方法 panic |
| 886 | 队列繁忙，请稍后重试 |
| 888 | 等待结果超时（不代表业务未执行；有副作用的操作勿盲目重试） |

## WebSocket

连接 `ws://127.0.0.1:8080/ws`，发送：

```json
{ "handle": "demo/Test", "req_id": 1, "data": "eyJhIjoiaGVsbG8ifQ==" }
```

`data` 由 Go 的 `[]byte` 序列化为 Base64；以上为 `{"a":"hello"}` 的 UTF-8 字节编码。响应会原样带回非零 `req_id` 用于关联请求，消息格式见[设计文档](docs/DESIGN.md#33-websocket-链路-routewsmid)。

## 示例

- [examples/basic](examples/basic/main.go) — 基础 HTTP 服务与参数映射（`demo/Test`）
- [examples/queue](examples/queue/main.go) — 线程安全队列用法
- [examples/chan](examples/chan/main.go) — 协程通道示例
- [examples/metadata](examples/metadata/main.go) — 函数元数据导入导出

## 开发

```bash
go build ./...
go vet ./...
go test ./...
```

## 文档

- [设计文档](docs/DESIGN.md)：架构、请求链路、队列模型、注册规则、错误码约定

## License

[Apache License 2.0](LICENSE)
