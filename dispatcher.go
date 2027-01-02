package autoRoute

import (
	"context"
	"fmt"
	"reflect"
	"sync"

	"github.com/odinZzzzz/autoRoute/tool"
	"google.golang.org/protobuf/proto"
)

// reqChannel 全局有界请求队列
var reqChannel chan *tool.ReqData

// groupChannels 按 handler 分组的独立队列（仅 RouteOpt.Groups 中配置的组会有）。
// startQueueWatch 在开始监听前写入；之后只读。
var groupChannels map[string]chan *tool.ReqData

// queueFor 返回该 handler 应使用的队列：配置了独立分组队列就用它，否则回落全局队列。
func queueFor(handlerName string) chan *tool.ReqData {
	if groupChannels != nil {
		if q, ok := groupChannels[handlerName]; ok {
			return q
		}
	}
	return reqChannel
}

// FncCall 根据 ReqData 执行注册的业务方法, 供队列消费协程调用
func (a *AutoRoute) FncCall(r *tool.ReqData) interface{} {
	// 优先执行调度层捕获的版本，重注册同名组不会把旧入参交给新方法。
	if r.HandlerData != nil {
		if method, ok := r.HandlerData.(*handlerData); ok {
			if res, ok := method.FuncContext(r.Ctx, r.Param); ok {
				return res
			}
			return nil
		}
	}
	handlerMapMu.RLock()
	method, ok := AutoHandlerMap[r.HandlerName][r.MethodName]
	handlerMapMu.RUnlock()
	if ok {
		if res, ok := method.FuncContext(r.Ctx, r.Param); ok {
			return res
		}
		return nil
	}
	return errResp(codeNotFound, "接口不存在")
}

// QueueMid 非阻塞投递；已取消返回 888，队列满返回 886，成功返回 nil。
func (a *AutoRoute) QueueMid(req *tool.ReqData) interface{} {
	resp, _ := enqueue(req)
	return resp
}

func enqueue(req *tool.ReqData) (interface{}, int) {
	// 不能只把 Done 和发送放进同一个 select：两者同时就绪时仍可能入队。
	if req.Ctx != nil && req.Ctx.Err() != nil {
		return errResp(codeTimeout, "接口繁忙,请重试"), codeTimeout
	}
	q := queueFor(req.HandlerName)
	if q == nil {
		return errResp(codeInternal, "服务未启动"), codeInternal
	}
	select {
	case q <- req:
		return nil, codeOK
	default:
		return errResp(codeBusy, "接口队列繁忙,稍后重试"), codeBusy
	}
}

// queueWatch 记录一轮服务的消费协程；stopWorkers 让空闲/当前任务结束后的 worker 退出。
type queueWatch struct {
	stop chan struct{}
	once sync.Once
	wg   sync.WaitGroup
}

func (w *queueWatch) stopWorkers() {
	if w == nil {
		return
	}
	w.once.Do(func() { close(w.stop) })
}

// wait 等待本组消费协程全部退出（测试/嵌入式调用可用；StartServer 不等待超时中的业务任务）。
func (w *queueWatch) wait() {
	if w != nil {
		w.wg.Wait()
	}
}

// startQueueWatch 启动一组消费协程
func startQueueWatch(app *AutoRoute) *queueWatch {
	w := &queueWatch{stop: make(chan struct{})}
	launch := func(q chan *tool.ReqData) {
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			queueWorkerUntil(app, q, w.stop)
		}()
	}
	for i := 0; i < RouteOpt.WorkerNum; i++ {
		launch(reqChannel)
	}
	LogDebug(fmt.Sprintf("队列消费协程启动成功, 数量 %d", RouteOpt.WorkerNum))

	// 按 handler 分组的独立队列（隔离限流）：每组自己的容量与消费协程数
	if len(RouteOpt.Groups) == 0 {
		return w
	}
	groupChannels = make(map[string]chan *tool.ReqData, len(RouteOpt.Groups))
	for group, opt := range RouteOpt.Groups {
		size := opt.QueueSize
		if size <= 0 {
			size = RouteOpt.QueueSize
		}
		workers := opt.WorkerNum
		if workers <= 0 {
			workers = RouteOpt.WorkerNum
		}
		ch := make(chan *tool.ReqData, size)
		groupChannels[group] = ch
		for i := 0; i < workers; i++ {
			launch(ch)
		}
		LogDebug(fmt.Sprintf("队列消费协程启动成功, 分组 %s 数量 %d", group, workers))
	}
	return w
}

// queueWorker 单个消费协程: 执行业务方法并把结果回写到请求方
func queueWorker(app *AutoRoute, queue <-chan *tool.ReqData) {
	queueWorkerUntil(app, queue, nil)
}

// queueWorkerUntil 消费一个队列；stop 关闭后不再接收新任务，当前业务方法结束后退出。
func queueWorkerUntil(app *AutoRoute, queue <-chan *tool.ReqData, stop <-chan struct{}) {
	for {
		req, ok := nextReq(queue, stop)
		if !ok {
			return
		}
		if stop != nil {
			select {
			case <-stop:
				return
			default:
			}
		}
		executeReq(app, req)
	}
}

func nextReq(queue <-chan *tool.ReqData, stop <-chan struct{}) (*tool.ReqData, bool) {
	if stop == nil {
		req, ok := <-queue
		return req, ok
	}
	select {
	case <-stop:
		return nil, false
	case req, ok := <-queue:
		if !ok {
			return nil, false
		}
		return req, true
	}
}

func executeReq(app *AutoRoute, req *tool.ReqData) {
	defer func() {
		if err := recover(); err != nil {
			LogErr(fmt.Errorf("handler %s/%s 执行异常: %v", req.HandlerName, req.MethodName, err))
			deliver(req, errResp(codeInternal, "接口内部错误"))
		}
	}()
	// 排队期间调用方可能已经离开。旧签名不能感知取消，也必须跳过。
	if req.Ctx != nil && req.Ctx.Err() != nil {
		deliver(req, errResp(codeTimeout, "接口繁忙,请重试"))
		return
	}
	deliver(req, app.FncCall(req))
}

// deliver 向请求方回写结果, 不阻塞消费协程
func deliver(req *tool.ReqData, result interface{}) {
	if req.ResultChan == nil {
		return
	}
	select {
	case req.ResultChan <- result:
	default:
		// 请求方已超时离开, 丢弃结果
	}
}

// invoke 核心调度入口: 预处理 -> 参数构造 -> 入队 -> 等待结果
// 返回 (业务结果, 错误码); 错误码为 codeOK 时 result 即为业务返回值
func (a *AutoRoute) invoke(handlerName, methodName string, merged map[string]any, raw []byte, useProto bool) (interface{}, int) {
	return a.invokeContext(context.Background(), handlerName, methodName, merged, raw, useProto)
}

// invokeContext 与 invoke 相同，但把 parent 作为业务 context 的父 context：
// HTTP 入口传请求 context（客户端断开即取消），测试/WS 传 Background。
func (a *AutoRoute) invokeContext(parent context.Context, handlerName, methodName string, merged map[string]any, raw []byte, useProto bool) (interface{}, int) {
	if parent == nil {
		parent = context.Background()
	}
	handlerMapMu.RLock()
	method, ok := AutoHandlerMap[handlerName][methodName]
	preHandler, hasPre := AutoHandlerMap[handlerName]["HandlerPre"]
	handlerMapMu.RUnlock()
	// HandlerPre 是预处理函数, 不允许被外部直接调用
	if !ok || methodName == "HandlerPre" {
		return errResp(codeNotFound, "接口不存在"), codeNotFound
	}

	// 预处理: 存在 HandlerPre 且返回 false 时拒绝访问
	if hasPre && !runHandlerPre(preHandler, []reflect.Value{reflect.ValueOf(merged)}) {
		return errResp(codeReject, "接口拒绝访问"), codeReject
	}

	// 构造业务入参
	var args []reflect.Value
	if method.InType == nil {
		// 无入参接口在两种模式下都无需解码。
		args = nil
	} else if useProto {
		if method.Define == nil {
			return errResp(codeParam, "接口未定义 proto 结构体"), codeParam
		}
		newData := reflect.New(method.Define)
		msg, ok := newData.Interface().(proto.Message)
		if !ok {
			return errResp(codeParam, "接口入参未实现 proto.Message"), codeParam
		}
		if err := proto.Unmarshal(raw, msg); err != nil {
			LogWarn(fmt.Sprintf("proto 反序列化失败 %s/%s: %v", handlerName, methodName, err))
			return errResp(codeParam, "序列化参数错误"), codeParam
		}
		args = []reflect.Value{newData}
	} else {
		arg, ok := buildArg(method.InType, merged)
		if !ok {
			return errResp(codeParam, "参数格式错误"), codeParam
		}
		args = []reflect.Value{arg}
	}

	// 超时窗口覆盖排队 + 执行；超时（或父 context 取消）时 cancel，使声明了
	// context.Context 首参的业务方法收到 ctx.Done() 并有机会提前退出。
	ctx, cancel := context.WithTimeout(parent, RouteOpt.Timeout)
	defer cancel()
	req := &tool.ReqData{
		Open:        true,
		HandlerName: handlerName,
		MethodName:  methodName,
		Param:       args,
		ResultChan:  make(chan interface{}, 1),
		Ctx:         ctx,
		HandlerData: &method,
	}
	if resp, code := enqueue(req); code != codeOK {
		return resp, code
	}

	// 业务方法可能在收到取消后立即返回，此时两个分支都就绪，取消优先。
	select {
	case res := <-req.ResultChan:
		if ctx.Err() == nil {
			return res, codeOK
		}
	case <-ctx.Done():
	}
	LogDebug(fmt.Sprintf("接口 %s/%s 超时或取消, 返回繁忙提示", handlerName, methodName))
	return errResp(codeTimeout, "接口繁忙,请重试"), codeTimeout
}

// RunHandlerPre 预处理函数 true 则通过, false 则拦截接口
func (a *AutoRoute) RunHandlerPre(handlerName string, args []reflect.Value) bool {
	handlerMapMu.RLock()
	handler, ok := AutoHandlerMap[handlerName]["HandlerPre"]
	handlerMapMu.RUnlock()
	if ok {
		return runHandlerPre(handler, args)
	}
	return true
}
