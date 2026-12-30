<div align="center">
<br/>
<br/>
  <h1 align="center">AutoRoute</h1>
  <p align="center">Gin 框架的自动路由中间件 —— 极速创建 · 极速开发</p>
  <p>
    <a href="#快速开始">快速开始</a> ·
    <a href="#目录结构">目录结构</a> ·
    <a href="#api-概览">API 概览</a> ·
    <a href="docs/DESIGN.md">设计文档</a> ·
    <a href="#示例">示例</a>
  </p>
</div>

## 项目简介

AutoRoute 是一个基于 [Gin](https://github.com/gin-gonic/gin) 的自动路由库：

- 注册一个 `struct` 即自动暴露一组 HTTP / WebSocket 接口，无需逐个手写路由
- URL 即接口地址：`/{handlerGroup}/{methodName}`
- 参数自动适配：`map` / 结构体 / 结构体指针，query、form、JSON、multipart 自动合并；业务方法可选声明 `context.Context` 首参
- 内置统一请求队列、超时保护（支持协作式取消）、预处理拦截（`HandlerPre`）与统一错误码
- 内置优雅停机：SIGINT/SIGTERM（或 `StartOption.Stop` 关闭）触发 `http.Server.Shutdown`，停止接收新请求并等待在途 HTTP 请求完成（`ShutdownTimeout` 可配，默认 5s）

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

```bash
go run ./examples/basic
```

仓库中的 `examples/basic` 注册了 `demo/Test`，运行后访问 `http://127.0.0.1:8080/demo/Test?a=hello`。若运行上面的独立示例，则访问 `http://127.0.0.1:8080/game/Login?token=12306&a=hello`。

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
{ "handle": "game/Login", "req_id": 1, "data": { "token": "12306", "a": "hello" } }
```

此消息对应上面的 `game/Login` 示例。运行 `examples/basic` 时将 `handle` 换成 `demo/Test`。响应原样带回 `req_id`（包括 `0`）。`data` 推荐使用 JSON 对象；旧版 Base64 编码的 JSON 仍可使用。开启 `UseProto` 时传入 Protobuf 字节的 Base64 字符串。详见[设计文档](docs/DESIGN.md#33-websocket-链路-routewsmid)。

## 示例

- [examples/basic](examples/basic/main.go) — 基础 HTTP 服务（含预处理与参数映射）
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

[MIT](LICENSE)
