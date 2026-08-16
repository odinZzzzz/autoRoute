package autoRoute

import (
	"fmt"
	"log"
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/odinZzzzz/autoRoute/tool"
	"golang.org/x/sync/errgroup"
)

// AutoHandlerMap 全局路由表, 注册写入与请求读取并发安全
var (
	AutoHandlerMap = make(map[string]map[string]handlerData)
	handlerMapMu   sync.RWMutex
)
var RouteOpt = RouteOption{
	Debug:    false,
	UseProto: false,
}

// App 全局路由实例,在 StartServer 启动阶段完成赋值
var App *AutoRoute

type AutoRoute struct {
}

type RouteOption struct {
	Debug    bool // 是否开启Debug调试详细日志
	UseProto bool //接口接参使用protoBuf

	// 接口超时时间,默认 8s
	Timeout time.Duration
	// 请求队列容量,默认 10,队列满时直接返回 code=886
	QueueSize int
	// 队列消费协程数,默认 CPU 核数
	WorkerNum int
}

type AutoHandler struct {
	HandlerName string
}

func (a *AutoRoute) Register(group string, handler interface{}) {
	a.registerHandler(group, handler)
}

// FncCall 根据 ReqData 执行注册的业务方法,供队列消费协程调用
func (a *AutoRoute) FncCall(r *tool.ReqData) interface{} {
	handlerMapMu.RLock()
	handler := AutoHandlerMap[r.HandlerName]
	method, ok := handler[r.MethodName]
	handlerMapMu.RUnlock()
	if ok {
		if res, ok := method.Func(r.Param); ok {
			return res
		}
		return nil
	}
	return map[string]any{
		"code": 404,
		"msg":  "接口不存在",
	}
}

type StartOption struct {
	Port int
	Host string

	InitHandler func(route *AutoRoute)
	Option      RouteOption
}

var reqChannel chan *tool.ReqData

func StartServer(option StartOption) *AutoRoute {

	RouteOpt = option.Option
	// 配置兜底,保证任何未显式配置的字段都有合理默认值
	if RouteOpt.Timeout <= 0 {
		RouteOpt.Timeout = 8 * time.Second
	}
	if RouteOpt.QueueSize <= 0 {
		RouteOpt.QueueSize = 10
	}
	if RouteOpt.WorkerNum <= 0 {
		RouteOpt.WorkerNum = runtime.NumCPU()
	}
	if option.InitHandler == nil {
		option.InitHandler = func(route *AutoRoute) {}
	}
	reqChannel = make(chan *tool.ReqData, RouteOpt.QueueSize)

	if !RouteOpt.Debug {
		gin.SetMode(gin.ReleaseMode)
	}
	var g errgroup.Group
	r := gin.New()
	r.Use(gin.Recovery())

	aRoute := &AutoRoute{}
	// 必须在启动队列消费协程之前完成赋值
	App = aRoute

	addWsListener(r, aRoute)
	option.InitHandler(aRoute)
	addr := fmt.Sprintf("%s:%d", option.Host, option.Port)
	r.Use(aRoute.RouteMid)
	server01 := &http.Server{
		Addr:         addr,
		Handler:      r,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 15 * time.Second,
	}
	go startQueueWatch(aRoute)
	LogDebug(fmt.Sprintf("autoRouteServer%s 启动成功", addr))
	LogDebug(asciiBanner)
	g.Go(func() error {
		return server01.ListenAndServe()
	})
	if err := g.Wait(); err != nil {
		log.Fatal(err)
	}
	return aRoute
}

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域请求
	},
}

// startQueueWatch 启动一组消费协程,串行消费全局请求队列
func startQueueWatch(app *AutoRoute) {
	for i := 0; i < RouteOpt.WorkerNum; i++ {
		go queueWorker(app)
	}
	LogDebug(fmt.Sprintf("队列消费协程启动成功, 数量 %d", RouteOpt.WorkerNum))
}

// queueWorker 单个消费协程: 执行业务方法并把结果回写到请求方
func queueWorker(app *AutoRoute) {
	for req := range reqChannel {
		func() {
			defer func() {
				if err := recover(); err != nil {
					LogErr(fmt.Errorf("handler %s/%s 执行异常: %v", req.HandlerName, req.MethodName, err))
					deliver(req, map[string]any{
						"code": codeInternal,
						"msg":  "接口内部错误",
					})
				}
			}()
			deliver(req, app.FncCall(req))
		}()
	}
}

// deliver 向请求方回写结果,不阻塞消费协程
func deliver(req *tool.ReqData, result interface{}) {
	if req.ResultChan == nil {
		return
	}
	select {
	case req.ResultChan <- result:
	default:
		// 请求方已超时离开,丢弃结果
	}
}

func addWsListener(r *gin.Engine, app *AutoRoute) {
	LogDebug("Websocket 服务监听成功")
	r.GET("/ws", func(c *gin.Context) {
		conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		for {
			messageType, p, err := conn.ReadMessage()
			if err != nil {
				err := conn.Close()
				if err != nil {
					LogErr(err)
				}
				break
			}
			app.RouteWSMid(conn, messageType, p)
		}
	})
}

const asciiBanner = `
        _        _____                             _____ _             _           _
   /\  | |      / ____|                           / ____| |           | |         | |
  /  \ | |_ ___| (___   ___ _ ____   _____ _ __  | (___ | |_ __ _ _ __| |_ ___  __| |
 / /\ \| __/ _ \\___ \ / _ \ '__\ \ / / _ \ '__|  \___ \| __/ _| | '__| __/ _ \/ _| |
/ ____ \ |_| (_) |___) |  __/ |   \ V /  __/ |     ____) | || (_| | |  | ||  __/ (_| |
/_/    \_\__\___/_____/ \___|_|    \_/ \___|_|    |_____/ \__\__,_|_|   \__\___|\__,_|
`
