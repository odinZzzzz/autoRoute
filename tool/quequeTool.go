package tool

import (
	"context"
	"reflect"
	"sync"
)

type ReqData struct {
	Open        bool
	HandlerName string
	MethodName  string
	Param       []reflect.Value
	ResultChan  chan interface{}
	ProtoData   reflect.Value
	// Ctx 由调度层注入：业务方法声明 context.Context 首参时传给方法。
	// 直接构造 ReqData 调用 FncCall 时可为 nil，框架回落 context.Background()。
	Ctx context.Context
	// HandlerData 保存本次请求捕获的路由表版本；调度层使用它避免重注册后混用版本。
	// 直接构造 ReqData 调用 FncCall 时可为 nil，框架回落按名称查表。
	HandlerData interface{}
}

// Queue 队列结构体
type Queue struct {
	mu    sync.Mutex
	items []*ReqData // 使用切片存储队列元素
}

// Enqueue 入队操作
func (q *Queue) Enqueue(item *ReqData) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.items = append(q.items, item)
}

// Dequeue 出队操作
func (q *Queue) Dequeue() (*ReqData, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return nil, false // 队列为空
	}
	item := q.items[0]
	q.items = q.items[1:]
	return item, true
}

// Size 返回 Queue 的大小
func (q *Queue) Size() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

// IsEmpty 判断队列是否为空
func (q *Queue) IsEmpty() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items) == 0
}

// 声明一个 map，用于存储队列
var (
	queueMap = make(map[string]*Queue)
	queueMu  sync.Mutex
)

func GetQueueMap() map[string]*Queue {
	return queueMap
}
func GetQueue(key string) *Queue {
	queueMu.Lock()
	defer queueMu.Unlock()
	queue, exists := queueMap[key]
	if !exists {
		queue = &Queue{}      // 创建一个新的队列
		queueMap[key] = queue // 将新队列存入 map
	}
	return queue
}
