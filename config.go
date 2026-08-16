package autoRoute

import (
	"runtime"
	"time"
)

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
