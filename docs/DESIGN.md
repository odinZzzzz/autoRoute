# AutoRoute 设计文档

## 1. 项目定位

AutoRoute 是一个基于 [Gin](https://github.com/gin-gonic/gin) 的自动路由库：

- 注册一个 `struct` 即自动暴露一组 HTTP / WebSocket 接口，无需逐个手写路由；
- URL 即接口地址：`/{handlerGroup}/{methodName}`；
- 请求参数自动适配业务方法入参（`map`、结构体、结构体指针、proto 结构体）；
- 内置统一请求队列、超时保护、预处理拦截与统一错误码。

目标场景是“极速开发”，把路由注册、参数绑定、队列调度这些样板逻辑收敛到框架内部。

## 2. 总体架构

```text
                        ┌─────────────────────────────────────────────┐
  HTTP 请求 ──► Gin ───►│ RouteMid (中间件)                            │
  WS 消息  ──► /ws ───► │ RouteWSMid (长连接分发)                      │
                        │   ├─ 参数解析 (JSON / query / proto)         │
                        │   ├─ HandlerPre 预处理拦截                   │
                        │   └─ 参数适配 buildArg                        │
                        └──────────────────┬──────────────────────────┘
                                           │ ReqData
                                           ▼
                        ┌─────────────────────────────────────────────┐
                        │ 全局有界队列 reqChannel (QueueSize)          │
                        │  ──► 消费协程 × WorkerNum                    │
                        │       ├─ FncCall 反射执行业务方法            │
                        │       └─ recover 兜底 + 结果回写             │
                        └──────────────────┬──────────────────────────┘
                                           │ ResultChan (容量 1)
                                           ▼
                        调用方 select 等待结果 / 超时返回 code=888
```

所有请求（HTTP 与 WS 统一）都经过同一个 `invoke` 入口，保证两种通道行为一致。

## 3. 核心流程

### 3.1 启动流程 `StartServer`

1. 校验并补齐 `RouteOption` 默认值（超时、队列容量、消费协程数）；
2. 初始化全局请求队列 `reqChannel`；
3. 创建 `AutoRoute` 实例并赋值给全局 `App`（必须先于队列协程启动）；
4. 注册 `/ws` 长连接监听，执行用户 `InitHandler` 完成业务注册；
5. 挂载 `RouteMid` 全局中间件，启动 `WorkerNum` 个消费协程；
6. `ListenAndServe` 阻塞运行，服务异常时 `log.Fatal` 退出。

### 3.2 HTTP 请求链路 `RouteMid`

1. 按 `/` 切分 URL，取 `handlerName`、`methodName`，路径不足两段直接放行；
2. 非 proto 模式：合并 form / JSON body 与 query 参数，query 优先级最高；
3. proto 模式：保留原始 body 字节，仅解析 query/form 供预处理使用；
4. 调用 `invoke`：
   - 方法不存在或直接调用 `HandlerPre` → `404`；
   - `HandlerPre` 返回 false → `400` 拦截；
   - 构造入参：`map` 直传 / 结构体按字段名（首字母自动大写）映射 / proto 反序列化；
   - 投递队列，投递失败（队列满）→ `886`；
   - 等待结果或超时 → `888`；
5. `SendMsg` 以 HTTP 200 + JSON 返回。

### 3.3 WebSocket 链路 `RouteWSMid`

消息格式：

```json
{ "handle": "demo/Test", "req_id": 1, "data": { "a": "hello" } }
```

- `handle`：`handlerName/methodName`，缺少 `/` 返回 `404`；
- `req_id`：传入的整数原样带回（包括 `0`）；省略时响应也省略；
- `data`：普通模式下传 JSON 对象，也兼容旧客户端的 Base64 编码 JSON。省略或传 `null` 等同空参数。proto 模式下传 Protobuf 二进制字节的 Base64 字符串。数据解析失败返回 `401`，后续请求仍可使用同一连接。

响应格式：

```json
{ "req_id": 1, "data": { "code": 200, "data": { "msg1": "hello" } } }
```

### 3.4 参数适配规则

业务方法第一个入参支持三类，框架在 `buildArg` 中自动适配：

| 入参类型 | 适配方式 |
| --- | --- |
| 无入参 | 直接调用,不绑定任何参数 |
| `map[string]interface{}` | 直接传入合并后的参数 map |
| 结构体 / 结构体指针 | 按字段名自动映射，`a` → `A`，支持数值类型转换 |
| proto 结构体指针（`UseProto=true`） | 用 `proto.Unmarshal` 反序列化原始 body |

不支持的入参类型返回 `401 参数格式错误`。方法可以没有返回值，此时框架回写 `nil`。
参数合并支持 query、form-urlencoded、multipart/form-data 文本字段与 JSON body，query 优先级最高。

## 4. 注册与反射规则

`Register(group, handler)` 通过反射扫描 handler 的导出方法：

- 仅接受 `struct` 或 `struct` 指针；
- `AutoHandler` 上定义的辅助方法（如 `Suc`）不会被注册成业务接口；
- `HandlerPre` 被注册为预处理函数，外部 URL 不可直接调用；
- 指针接收者的方法需要以指针形式注册（`&xxxHandler{}`）。注册时缓存绑定接收者的方法，调用时直接执行；同名组重新注册时更新绑定。

注册期会对方法签名做校验，非法签名直接跳过并输出启动警告（快速失败），避免请求阶段才 panic：

- 业务方法最多一个入参；
- 入参只支持 `map[string]interface{}`、结构体、结构体指针（`UseProto=true` 时必须是实现 `proto.Message` 的结构体指针）；
- `HandlerPre` 签名必须是 `func(map[string]interface{}) (bool | *bool)`。

路由表使用读写锁保护，注册写入与请求读取并发安全。

示例：

```go
type gameHandler struct {
    autoRoute.AutoHandler
}

// 预处理：token 校验失败则整体拦截
func (c gameHandler) HandlerPre(msg map[string]interface{}) bool {
    return msg["token"] == "12306"
}

// query 参数 a / token 自动映射到结构体字段 A
func (c gameHandler) Login(msg *game.LoginDefine) interface{} {
    return c.Suc(map[string]any{"uid": 10000001, "msg": msg.A})
}
```

请求 `GET /game/Login?token=12306&a=hello` 即可命中 `Login`。

## 5. 队列与并发模型

### 5.1 设计目标

- 有界队列：避免瞬时流量打爆服务，队列满直接快速失败（`886`）；
- 超时隔离：单个接口慢不会无限挂起调用方（`888`）；
- 协程存活：业务 panic 由消费协程 recover，不影响其他请求；
- 结果回写不阻塞：消费协程用容量 1 的 `ResultChan` + `select-default` 回写，请求方超时离开也不会把消费协程卡死。

### 5.2 关键实现

```go
// 投递：非阻塞，队列满返回 code=886
select {
case reqChannel <- req:
    return nil
default:
    return busy // code=886
}

// 消费：结果回写永不阻塞
func deliver(req *tool.ReqData, result interface{}) {
    select {
    case req.ResultChan <- result:
    default: // 请求方已超时，丢弃结果
    }
}

// 调用方：select 等待结果或超时
select {
case res := <-req.ResultChan:
    return res, codeOK
case <-ctx.Done():
    return timeout, codeTimeout
}
```

> 历史问题说明：旧实现会在超时路径 `close(resultChan)`，而消费协程仍在向该 channel 发送，导致“send on closed channel” panic，进而整个队列消费协程退出，后续请求全部挂死。当前实现通过“永不关闭 + 缓冲回写”彻底消除该问题。

### 5.3 参数

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `RouteOption.QueueSize` | 10 | 全局队列容量 |
| `RouteOption.WorkerNum` | CPU 核数 | 消费协程数 |
| `RouteOption.Timeout` | 8s | 单接口等待结果的最长耗时 |

## 6. 错误码约定

| code | 含义 |
| --- | --- |
| 200 | 成功（业务侧由 `Suc` 包装，或业务自行返回） |
| 400 | 预处理 `HandlerPre` 拦截 |
| 401 | 参数解析失败 / proto 反序列化失败 / 不支持的入参类型 |
| 404 | 接口或 handler 不存在 |
| 500 | 业务方法 panic，由消费协程兜底返回 |
| 886 | 请求队列已满，快速失败 |
| 888 | 接口超时（`Timeout` 内未返回） |

## 7. 目录结构

```text
config.go          运行配置 RouteOption 与默认值
server.go          启动流程、全局实例、WebSocket 入口
registry.go        路由表、反射注册与签名校验
dispatcher.go      核心调度：请求队列、消费协程、invoke
transport.go       网络层公共抽象（路径解析、耗时统计）
transport_http.go  HTTP 传输层
transport_ws.go    WebSocket 传输层
params.go          参数合并与结构体映射
response.go        统一错误码与响应构造
log.go             日志工具
autoRoute_test.go  调度核心的单元测试
tool/              通用工具包（ReqData、线程安全队列、元数据）
examples/          可运行示例（basic / queue / chan / metadata）
```

## 8. 已知限制与后续规划

- proto 模式仅支持入参反序列化，响应仍按 JSON 序列化返回；
- 已支持按 handler 分组的独立队列（`RouteOption.Groups`：每组独立 `QueueSize`/`WorkerNum`，隔离限流——一个慢组打满自己的队列不会占用全局队列与其他组 worker；未配置的组仍走全局队列）；优先级队列尚未实现；
- `Timeout` 触发后业务方法仍会执行完毕（结果被丢弃），不支持真正取消；
- 优雅停机已支持：`StartOption.ShutdownTimeout`（默认 5s）+ SIGINT/SIGTERM 或 `StartOption.Stop` 关闭 → `http.Server.Shutdown` 停止接收新请求并等待在途 HTTP 请求完成（WebSocket 长连接不在 Shutdown 等待范围内）；其他 `ListenAndServe` 错误仍 `log.Fatal`；
- WS 鉴权依赖业务侧 `HandlerPre`，框架不维护连接级登录态。
