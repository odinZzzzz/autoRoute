package autoRoute

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/odinZzzzz/autoRoute/tool"
	"golang.org/x/sync/errgroup"
)

// App 全局路由实例,在 StartServer 启动阶段完成赋值
var App *AutoRoute

// RouteOpt 全局运行配置,在 StartServer 启动阶段完成赋值
var RouteOpt = RouteOption{}

// AutoRoute 路由实例
type AutoRoute struct{}

// StartOption 服务启动参数
type StartOption struct {
	Port int
	Host string

	InitHandler func(route *AutoRoute)
	Option      RouteOption
	// ShutdownTimeout 优雅停机的等待上限（<=0 用默认 5s）：停止接收新连接后等
	// 在途 HTTP 请求完成；超时则放弃剩余请求（Shutdown 返回 context deadline）。
	ShutdownTimeout time.Duration
	// Stop 可选的停机触发器：关闭该 channel 等价于收到 SIGINT/SIGTERM（测试/嵌入式
	// 调用方可自行控制时机）。nil = 只监听系统信号。
	Stop <-chan struct{}
}

// StartServer 启动 HTTP/WebSocket 服务, 阻塞运行直到服务异常退出
func StartServer(option StartOption) *AutoRoute {
	RouteOpt = option.Option
	RouteOpt.normalize()
	if option.InitHandler == nil {
		option.InitHandler = func(route *AutoRoute) {}
	}
	reqChannel = make(chan *tool.ReqData, RouteOpt.QueueSize)
	// 新的一轮服务不能沿用上一轮的 handler 分组队列。
	groupChannels = nil

	if !RouteOpt.Debug {
		gin.SetMode(gin.ReleaseMode)
	}

	aRoute := &AutoRoute{}
	// 必须在启动队列消费协程之前完成赋值
	App = aRoute

	r := gin.New()
	r.Use(gin.Recovery())
	addWsListener(r, aRoute)
	option.InitHandler(aRoute)
	r.Use(aRoute.RouteMid)

	addr := fmt.Sprintf("%s:%d", option.Host, option.Port)
	server := &http.Server{
		Addr:         addr,
		Handler:      r,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 15 * time.Second,
	}
	// 同步注册队列消费协程（startQueueWatch 只起 goroutine 后立即返回）：
	// 保证在监听开始前 worker 已就绪，也避免异步读全局 reqChannel/RouteOpt 的竞态。
	queueWatch := startQueueWatch(aRoute)

	LogDebug(fmt.Sprintf("autoRouteServer%s 启动成功", addr))
	LogDebug(asciiBanner)

	shutdownTimeout := option.ShutdownTimeout
	if shutdownTimeout <= 0 {
		shutdownTimeout = 5 * time.Second
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var g errgroup.Group
	g.Go(func() error {
		return server.ListenAndServe()
	})
	// 优雅停机：SIGINT/SIGTERM 或 option.Stop 关闭 → 停止接收新请求并在
	// shutdownTimeout 内等待在途 HTTP 请求结束。
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		select {
		case <-ctx.Done():
		case <-option.Stop:
		}
		sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := server.Shutdown(sctx); err != nil {
			LogErr(fmt.Errorf("autoRoute 优雅停机失败: %w", err))
		}
	}()
	if err := g.Wait(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	// ListenAndServe 在停机开始时就可能返回；必须等 Shutdown 把在途 HTTP
	// 请求排空（或 ShutdownTimeout 到期）后，StartServer 才能返回。
	<-shutdownDone
	queueWatch.stopWorkers()
	return aRoute
}

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域请求
	},
}

// addWsListener 注册 /ws 长连接入口, 每条连接在独立协程中串行读取消息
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
				if err := conn.Close(); err != nil {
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
