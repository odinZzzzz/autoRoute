package autoRoute

import (
	"runtime"
	"time"
)

// QueueOption 单个 handler 分组的独立队列配置（可选，按组隔离限流）。
// 零值字段回落到全局 QueueSize / WorkerNum。
type QueueOption struct {
	QueueSize int // 该组队列容量；<=0 用全局 QueueSize
	WorkerNum int // 该组独立消费协程数；<=0 用全局 WorkerNum
}

// RouteOption 框架运行配置
type RouteOption struct {
	Debug    bool // 是否开启Debug调试详细日志
	UseProto bool // 接口接参使用protoBuf

	// 接口超时时间,默认 8s
	Timeout time.Duration
	// 请求队列容量,默认 10,队列满时直接返回 code=886
	QueueSize int
	// 队列消费协程数,默认 CPU 核数
	WorkerNum int

	// Groups 按 handler 分组的独立队列（key = Register 时的 group 名）。
	// 配置后该组的请求进入自己的队列、由独立 worker 消费（隔离限流）：一个慢组
	// 打满自己的队列不会占用全局队列与其他组的 worker；未配置的组仍走全局队列。
	Groups map[string]QueueOption
}

// normalize 补齐未配置字段的默认值
func (o *RouteOption) normalize() {
	if o.Timeout <= 0 {
		o.Timeout = 8 * time.Second
	}
	if o.QueueSize <= 0 {
		o.QueueSize = 10
	}
	if o.WorkerNum <= 0 {
		o.WorkerNum = runtime.NumCPU()
	}
}
