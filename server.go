package autoRoute

import (
	"fmt"
	"log"
	"net/http"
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
}

// StartServer 启动 HTTP/WebSocket 服务, 阻塞运行直到服务异常退出
func StartServer(option StartOption) *AutoRoute {
	RouteOpt = option.Option
	RouteOpt.normalize()
	if option.InitHandler == nil {
		option.InitHandler = func(route *AutoRoute) {}
	}
	reqChannel = make(chan *tool.ReqData, RouteOpt.QueueSize)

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
	go startQueueWatch(aRoute)

	LogDebug(fmt.Sprintf("autoRouteServer%s 启动成功", addr))
	LogDebug(asciiBanner)

	var g errgroup.Group
	g.Go(func() error {
		return server.ListenAndServe()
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
