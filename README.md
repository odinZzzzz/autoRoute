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

**English summary:** AutoRoute is a Go/Gin library for reflection-based automatic routing. Register a handler group once to expose supported methods through HTTP and WebSocket, with parameter binding, bounded queues, a pre-handler hook, and cooperative cancellation. It is intended for lightweight API development and prototypes, not a durable job queue or an authentication framework.

- **自动路由（Automatic routing）：**注册 `struct` 或结构体指针，以 `/{handlerGroup}/{methodName}` 访问符合签名要求的导出方法。
- **参数适配（Parameter binding）：**支持无入参、`map`、结构体和结构体指针；HTTP query、form、JSON、multipart 文本参数自动合并。
- **双协议（HTTP & WebSocket）：**HTTP 路由与 `/ws` 消息共享同一调度器；WebSocket 支持 JSON 对象与旧版 Base64 载荷。
- **请求调度（Bounded queue）：**队列满返回 `886`，超时返回 `888`；支持独立分组队列和 `context.Context` 协作式取消。
- **生命周期（Workers）：**停服后停止该轮全局/分组 worker；执行中的业务方法结束后退出，下一轮启动不复用旧分组队列。
- **路由版本（Snapshots）：**每次请求捕获方法、预处理和入参版本；同名组重新注册不会把旧请求交给新方法。
- **预处理（HandlerPre）：**可注册预处理检查，返回 false 时拒绝请求；仍需业务方自行实现实际鉴权。
- **优雅停机（Shutdown）：**SIGINT/SIGTERM 或关闭 `StartOption.Stop` 会触发 `http.Server.Shutdown`（`ShutdownTimeout` 默认 5s）；`StartServer` 会等待在途 HTTP 请求排空或 `ShutdownTimeout` 到期后返回。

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
| 能否用同一服务处理 HTTP 和 WebSocket？ / Can I reuse HTTP and WS handlers? | HTTP 按路径调度，WebSocket 按 `handle` 调度，同组使用相同队列。 / Yes: both use the same queue for each group. |
| 队列满与超时有什么区别？ / Queue full vs timeout? | `886`：未入队；`888`：超时或已取消，进行中的操作仍可能完成。 / Not admitted vs. canceled or timed out; running operations may still finish. |
| 能否替代持久任务队列或鉴权框架？ / Durable job queue or auth? | 不能。队列在进程内，鉴权和幂等需另行设计。 / No: in-process queues and application-owned authentication and idempotency. |

For side-effecting operations, treat a timeout after admission as an unknown execution outcome rather than proof of failure. Use application-level reconciliation or idempotency where appropriate; AutoRoute does not implement those safeguards for you.

### 排队超时与协作式取消

`RouteOption.Timeout` 覆盖排队和执行。入队前已取消的请求不占队列；排队期间取消或超时的请求仍占一个位置，直到 worker 取出并跳过，不调用业务方法。全局队列和分组队列规则相同。

业务方法开始执行后，框架不能强制中断。可在业务入参前声明 `context.Context`（也可只声明 ctx），将它传给下游操作。超时或 HTTP 客户端断开时，`ctx.Done()` 关闭。**收到 `888` 不代表已执行的写操作已回滚**，重试前仍需考虑幂等性。

```go
import "context"

func (c gameHandler) Slow(ctx context.Context, msg *loginDefine) interface{} {
	select {
	case <-ctx.Done():
		return map[string]any{"code": 888, "msg": ctx.Err().Error()}
	case <-doWork(ctx):
		return c.Suc(map[string]any{"uid": 10000001})
	}
}
```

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
| `(*AutoRoute).QueueMid(*tool.ReqData)` | 投递到全局或分组队列（已取消返回 888，队列满返回 886） |
| `(*AutoHandler).Suc(data)` | 包装成功响应 `{code:200, data}` |
| `FormatParam(map, struct)` | 手动把 map 映射到结构体 |

## 配置项

```go
type RouteOption struct {
	Debug     bool          // Debug 详细日志（默认 false）
	UseProto  bool          // 接口接参使用 protoBuf
	Timeout   time.Duration // 接口排队+执行超时（默认 8s；到时取消注入的 ctx）
	QueueSize int           // 请求队列容量（默认 10）
	WorkerNum int           // 队列消费协程数（默认 CPU 核数）
	// 按 handler 分组的独立队列（可选）：每组独立 QueueSize/WorkerNum，隔离限流；
	// 慢组打满自己的队列不影响全局队列与其他组
	Groups map[string]QueueOption
}

type QueueOption struct {
	QueueSize int // 该组队列容量；<=0 用全局 QueueSize
	WorkerNum int // 该组消费协程数；<=0 用全局 WorkerNum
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
| 888 | 排队或执行超时，或请求上下文已取消 |

## WebSocket

连接 `ws://127.0.0.1:8080/ws`，发送：

```json
{ "handle": "demo/Test", "req_id": 1, "data": "eyJhIjoiaGVsbG8ifQ==" }
```

以上是 `examples/basic` 的旧版 Base64 写法，等价于直接传 `"data":{"a":"hello"}`。响应原样带回 `req_id`（包括 `0`）。开启 `UseProto` 时传入 Protobuf 字节的 Base64 字符串。详见[设计文档](docs/DESIGN.md#33-websocket-链路-routewsmid)。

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
go test -race ./...
go test -cover ./...   # 2026-12-28 实测 95.2%
go test -run '^$' -bench BenchmarkFncCall -benchmem .
```

## 文档

- [设计文档](docs/DESIGN.md)：架构、请求链路、队列模型、注册规则、错误码约定

## License

[Apache License 2.0](LICENSE)
