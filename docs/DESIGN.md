# AutoRoute 设计文档

## 1. 项目定位

AutoRoute 是一个基于 [Gin](https://github.com/gin-gonic/gin) 的自动路由库：

- 注册一个 `struct` 即自动暴露一组 HTTP / WebSocket 接口，无需逐个手写路由；
- URL 即接口地址：`/{handlerGroup}/{methodName}`；
- 请求参数自动适配业务方法入参（`map`、结构体、结构体指针、proto 结构体）；
- 支持在业务入参前声明 `context.Context`，超时/请求取消时触发协作式取消；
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

HTTP 与 WS 请求都通过 `invokeContext` 调度，按 handler 选择分组队列或全局队列。

## 3. 核心流程

### 3.1 启动流程 `StartServer`

1. 校验并补齐 `RouteOption` 默认值（超时、队列容量、消费协程数）；
2. 初始化全局请求队列 `reqChannel`；
3. 创建 `AutoRoute` 实例并赋值给全局 `App`（必须先于队列协程启动）；
4. 注册 `/ws` 长连接监听，执行用户 `InitHandler` 完成业务注册；
5. 挂载 `RouteMid` 全局中间件，启动 `WorkerNum` 个消费协程；
6. `ListenAndServe` 阻塞运行，服务异常时 `log.Fatal` 退出；收到停机信号后等待 `server.Shutdown` 完成（或 `ShutdownTimeout` 到期）再返回。

### 3.2 HTTP 请求链路 `RouteMid`

1. 按 `/` 切分 URL，取 `handlerName`、`methodName`，路径不足两段直接放行；
2. 非 proto 模式：合并 form / JSON body 与 query 参数，query 优先级最高；
3. proto 模式：保留原始 body 字节，仅解析 query/form 供预处理使用；
4. 调用 `invokeContext(c.Request.Context(), ...)`：
   - 方法不存在或直接调用 `HandlerPre` → `404`；
   - `HandlerPre` 返回 false → `400` 拦截；
   - 构造入参：`map` 直传 / 结构体按字段名（首字母自动大写）映射 / proto 反序列化；
   - 创建带 `RouteOption.Timeout` deadline、以 HTTP 请求 ctx 为父的 ctx，注入 `ReqData.Ctx`；投递队列，投递失败（队列满）→ `886`；
   - 等待结果或超时/父 ctx 取消 → `888`；超时或取消时 `cancel()`，声明了 ctx 首参的业务方法会收到 `ctx.Done()`；
5. `SendMsg` 以 HTTP 200 + JSON 返回。

### 3.3 WebSocket 链路 `RouteWSMid`

消息格式：

```json
{ "handle": "demo/Test", "req_id": 1, "data": { "a": "hello" } }
```

- `handle`：`handlerName/methodName`，缺少 `/` 返回 `404`；
- `req_id`：传入的整数原样带回（包括 `0`）；省略时响应也省略；
- `data`：普通模式支持 JSON 对象或旧版 Base64 字符串（示例等价于 `"eyJhIjoiaGVsbG8ifQ=="`）。省略、空字符串或外层 `null` 表示空参数。非空 Base64 解码后必须是完整的 JSON 对象；无效 JSON、数组、标量或内层 `null` 均返回 `401`，不调用预处理或业务方法，后续请求仍可使用同一连接。proto 模式下传 Protobuf 字节的 Base64 字符串。

响应格式（业务字段示意）：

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

业务方法可在业务入参前声明 `context.Context`（也可只有 ctx：`func(ctx context.Context) interface{}`）。该 ctx 不占业务入参名额，由调度层注入并带 `RouteOption.Timeout` deadline。超时触发 `ctx.Done()`；HTTP 入口把 `c.Request.Context()` 作为父 ctx（客户端断开即取消）；WebSocket 入口以 `context.Background()` 为父（只受 `Timeout` 约束）。业务方法应把 ctx 继续传给下游 IO/查询以提前退出。已经开始执行的旧方法无法被强制中断；尚在队列中的请求按 §5.2 处理。

## 4. 注册与反射规则

`Register(group, handler)` 通过反射扫描 handler 的导出方法：

- 仅接受 `struct` 或 `struct` 指针；
- `AutoHandler` 上定义的辅助方法（如 `Suc`）不会被注册成业务接口；
- `HandlerPre` 被注册为预处理函数，外部 URL 不可直接调用；
- 指针接收者的方法需要以指针形式注册（`&xxxHandler{}`）。注册时缓存绑定接收者的方法，调用时直接执行；同名组重新注册时更新绑定。

单次请求进入调度时会在同一把读锁下捕获方法与 `HandlerPre`，入队时一并保存方法快照；worker 执行时不再按名称重查，因此同名组重新注册不会把旧入参交给新方法。

注册期会对方法签名做校验，非法签名直接跳过并输出启动警告（快速失败），避免请求阶段才 panic：

- 业务方法可选前置 `context.Context`，之后最多一个业务入参；ctx 必须是接收者之后的第一个参数；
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

// 可选 ctx：超时或 HTTP 请求断开时 ctx.Done() 关闭
func (c gameHandler) Wait(ctx context.Context, msg *game.LoginDefine) interface{} {
    <-ctx.Done()
    return map[string]any{"code": 888, "msg": ctx.Err().Error()}
}
```

请求 `GET /game/Login?token=12306&a=hello` 即可命中 `Login`。

## 5. 队列与并发模型

### 5.1 设计目标

- 有界队列：避免瞬时流量打爆服务，队列满直接快速失败（`886`）；
- 超时隔离：`886` 表示队列已满、未入队；`888` 表示超时或取消，无法单凭此码判断业务是否开始执行，有副作用的操作不要盲目重试；
- 协作式取消：声明 `context.Context` 首参的方法在超时或请求取消时收到 `ctx.Done()`，可以提前停止下游工作；
- 协程存活：业务 panic 由消费协程 recover，不影响其他请求；
- 结果回写不阻塞：消费协程用容量 1 的 `ResultChan` + `select-default` 回写，请求方超时离开也不会把消费协程卡死。

### 5.2 关键实现

```go
// 调度：参数绑定后、入队前创建 ctx，排队与执行共享同一个期限。
ctx, cancel := context.WithTimeout(parent, RouteOpt.Timeout)
defer cancel()
req.Ctx = ctx
// 入队前检查 ctx；已取消返回 888，队列满返回 886。
// worker 出队时再检查一次：已取消则跳过，不调用 FncCall。

// 消费：结果回写永不阻塞
func deliver(req *tool.ReqData, result interface{}) {
    select {
    case req.ResultChan <- result:
    default: // 缓冲区已满，不阻塞消费协程
    }
}

// 调用方：select 等待结果或超时
select {
case res := <-req.ResultChan:
    if ctx.Err() == nil { return res, codeOK }
case <-ctx.Done():
}
return timeout, codeTimeout
```

取消不会从 channel 中间移除元素，队列容量在出队时释放。全局和分组 worker 都在调用前检查，包含不接收 ctx 的旧方法。检查之后再发生取消，只能由业务协作退出；`888` 不保证撤销已经发生的副作用。

停机时 `StartServer` 会停止该轮 worker：空闲 worker 立即退出，正在执行的任务在当前方法返回后退出；分组队列在下一轮启动时清空重建，不关闭 channel，避免排队中的 enqueue 向已关闭 channel 发送。

> 历史问题说明：旧实现会在超时路径 `close(resultChan)`，而消费协程仍在向该 channel 发送，导致“send on closed channel” panic，进而整个队列消费协程退出，后续请求全部挂死。当前实现通过“永不关闭 + 缓冲回写”彻底消除该问题。

### 5.3 参数

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `RouteOption.QueueSize` | 10 | 全局队列容量 |
| `RouteOption.WorkerNum` | CPU 核数 | 消费协程数 |
| `RouteOption.Timeout` | 8s | 单接口排队+执行的最长耗时；到点时取消注入的 ctx（协作式） |

## 6. 错误码约定

| code | 含义 |
| --- | --- |
| 200 | 成功（业务侧由 `Suc` 包装，或业务自行返回） |
| 400 | 预处理 `HandlerPre` 拦截 |
| 401 | 参数解析失败 / proto 反序列化失败 / 不支持的入参类型 |
| 404 | 接口或 handler 不存在 |
| 500 | 业务方法 panic，由消费协程兜底返回 |
| 886 | 请求队列已满，快速失败 |
| 888 | 接口超时（`Timeout` 内未返回；父请求 ctx 取消也按此码返回） |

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
- 已取消的排队请求出队时跳过；执行中支持协作式取消，见 §5.2。WebSocket 入口只受 `Timeout` 约束，不随连接断开取消；
- 优雅停机已支持：`StartOption.ShutdownTimeout`（默认 5s）+ SIGINT/SIGTERM 或 `StartOption.Stop` 关闭 → `http.Server.Shutdown` 停止接收新请求并等待在途 HTTP 请求完成或超时后返回（WebSocket 长连接不在 Shutdown 等待范围内）；其他 `ListenAndServe` 错误仍 `log.Fatal`；
- WS 鉴权依赖业务侧 `HandlerPre`，框架不维护连接级登录态。

### 8.1 下一轮 TODO（2026-12-30 复查）

优先处理生命周期问题，再扩展协议。每项都应有可重复的回归测试，并通过全量 `-race`。

| 优先级 | 事项与依据 | 验收条件 |
|---|---|---|
| P2 · AR-4 | **WebSocket 断连取消**。当前串行读消息时无法在处理期间发现连接关闭。 | 客户端关闭后，正在等待的业务 ctx 在超时前收到取消；保留单读单写、响应顺序和 `req_id: 0`，另一连接不受影响。 |
| P2 · AR-5 | **防止重复启动与状态串扰**。`StartServer` 写入包级 `RouteOpt` / `reqChannel` / `App` / `groupChannels`，第二个实例会覆盖第一个实例的调度状态。 | 并发启动两个独立端口/队列实例时，请求不串到另一个实例；或明确拒绝重复启动并返回可处理错误。验证失败启动不留下半初始化状态。 |
| P2 · AR-6 | **WebSocket 与 HTTP 共享停机排空**。当前 `Shutdown` 只等待 HTTP 请求，WebSocket 长连接不等待、也不随 `Stop` 关闭。 | 建立 WS 连接并停在读取循环，触发 `Stop` 后有界时间内关闭连接、读取协程退出；普通 HTTP 在途请求仍按 `ShutdownTimeout` 排空，客户端收到明确关闭结果。 |
| P2 · AR-7 | **支持优先级队列**。当前已按 handler 分组隔离，但组内仍是 FIFO，无法保证紧急请求先出队。 | 同组高优先级请求先于低优先级出队，同优先级保持 FIFO；队列满、取消跳过、worker 回收和分组隔离语义保持，补充高负载下低优先级饥饿边界测试。 |

已完成（2026-12-31）：AR-1 等待 HTTP 停机完成。`StartServer` 现在等待 `server.Shutdown` 排空在途请求（或 `ShutdownTimeout` 到期）后再返回；`shutdown_test.go` 新增在途阻塞与超时返回两条回归；autoRoute 主包覆盖率 95.4%→**95.7%**。

已完成（2027-01-01）：AR-2 回收全局和分组 worker。`startQueueWatch` 注入 `queueWatch.stopWorkers()`，停服后空闲 worker 退出、执行中任务返回后退出；下一轮启动清空 `groupChannels` 不复用旧分组。新增 `TestQueueWatchStopReclaimsWorkers` 与 `TestStartServerResetsStaleGroupQueues` 回归；主包覆盖率 **95.5%**。

已完成（2027-01-02）：AR-3 固定单次请求的路由版本。`invokeContext` 在单次读锁下捕获方法与 `HandlerPre`，`tool.ReqData.HandlerData` 携带方法快照；`queueWorker/FncCall` 优先执行快照，避免重注册不同入参导致反射 panic。新增 `TestQueuedRequestKeepsCapturedRouteVersion`；主包覆盖率 **93.9%**（全量测试、`go vet`、`-race×3` 通过）。
