package autoRoute

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

type gracefulHandler struct {
	AutoHandler
}

// gracefulSlowStarted 测试钩子：Slow 进入 handler 时通知测试（容量 1，不阻塞）。
var gracefulSlowStarted = make(chan struct{}, 1)

func (gracefulHandler) Fast(msg map[string]interface{}) interface{} {
	return map[string]any{"code": 200, "fast": true}
}

func (gracefulHandler) Slow(msg map[string]interface{}) interface{} {
	select {
	case gracefulSlowStarted <- struct{}{}:
	default:
	}
	time.Sleep(300 * time.Millisecond)
	return map[string]any{"code": 200, "slow": true}
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// TestStartServerGracefulShutdown 验证优雅停机：
//   - 关闭 Stop → server.Shutdown 停止接收新连接，但等待在途 HTTP 请求完成；
//   - StartServer 正常返回（http.ErrServerClosed 不触发 log.Fatal）；
//   - 停机后新请求失败（不再监听）。
func TestStartServerGracefulShutdown(t *testing.T) {
	prevOpt, prevQueue, prevApp, prevGroups := RouteOpt, reqChannel, App, groupChannels
	t.Cleanup(func() { RouteOpt, reqChannel, App, groupChannels = prevOpt, prevQueue, prevApp, prevGroups })
	clearGroup(t, "graceful")
	for len(gracefulSlowStarted) > 0 {
		<-gracefulSlowStarted
	}

	port := freeTCPPort(t)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		StartServer(StartOption{
			Port:            port,
			Host:            "127.0.0.1",
			InitHandler:     func(r *AutoRoute) { r.Register("graceful", gracefulHandler{}) },
			Option:          RouteOption{Timeout: 5 * time.Second, QueueSize: 4, WorkerNum: 1},
			ShutdownTimeout: 3 * time.Second,
			Stop:            stop,
		})
	}()

	client := &http.Client{Timeout: 2 * time.Second}
	fastURL := fmt.Sprintf("http://127.0.0.1:%d/graceful/Fast", port)
	slowURL := fmt.Sprintf("http://127.0.0.1:%d/graceful/Slow", port)

	// 等服务器就绪（Fast 不睡）
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err := client.Get(fastURL)
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server 未启动: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 发起在途 Slow 请求（handler sleep 300ms）
	type res struct {
		status int
		err    error
		body   []byte
	}
	inflight := make(chan res, 1)
	go func() {
		resp, err := client.Get(slowURL)
		if err != nil {
			inflight <- res{err: err}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		inflight <- res{status: resp.StatusCode, body: b}
	}()

	// 等 Slow 真正进入 handler 再触发停机（避免抢跑）
	select {
	case <-gracefulSlowStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("Slow 请求未进入 handler")
	}
	close(stop)

	// Shutdown 还在等待在途 Slow 完成；StartServer 不能先返回。
	select {
	case <-done:
		t.Fatal("StartServer 在在途请求完成前返回")
	case <-time.After(50 * time.Millisecond):
	}
	select {
	case r := <-inflight:
		if r.err != nil {
			t.Fatalf("在途请求应完成: %v", r.err)
		}
		if r.status != http.StatusOK || !strings.Contains(string(r.body), "slow") {
			t.Fatalf("在途响应: %d %s", r.status, r.body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("在途请求未在 3s 内完成")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("StartServer 未在优雅停机后返回")
	}

	// 停机后新请求应失败（不再监听）
	client2 := &http.Client{Timeout: time.Second}
	if _, err := client2.Get(fastURL); err == nil {
		t.Error("停机后新请求不应成功")
	}
}

type shutdownHoldHandler struct {
	AutoHandler
	started chan struct{}
	release chan struct{}
}

func (h *shutdownHoldHandler) Fast(msg map[string]interface{}) interface{} {
	return map[string]any{"code": 200, "fast": true}
}

func (h *shutdownHoldHandler) Hold(msg map[string]interface{}) interface{} {
	close(h.started)
	<-h.release
	return map[string]any{"code": 200, "held": true}
}

// ShutdownTimeout 到期后 StartServer 应返回，即使业务 handler 仍未结束。
func TestStartServerReturnsAfterShutdownTimeout(t *testing.T) {
	prevOpt, prevQueue, prevApp, prevGroups := RouteOpt, reqChannel, App, groupChannels
	t.Cleanup(func() { RouteOpt, reqChannel, App, groupChannels = prevOpt, prevQueue, prevApp, prevGroups })
	clearGroup(t, "shutdown_hold")

	h := &shutdownHoldHandler{started: make(chan struct{}), release: make(chan struct{})}
	port := freeTCPPort(t)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		StartServer(StartOption{
			Port:            port,
			Host:            "127.0.0.1",
			InitHandler:     func(r *AutoRoute) { r.Register("shutdown_hold", h) },
			Option:          RouteOption{Timeout: 3 * time.Second, QueueSize: 4, WorkerNum: 1},
			ShutdownTimeout: 60 * time.Millisecond,
			Stop:            stop,
		})
	}()

	client := &http.Client{Timeout: 2 * time.Second}
	fastURL := fmt.Sprintf("http://127.0.0.1:%d/shutdown_hold/Fast", port)
	holdURL := fmt.Sprintf("http://127.0.0.1:%d/shutdown_hold/Hold", port)
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err := client.Get(fastURL)
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server 未启动: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	type result struct {
		status int
		err    error
	}
	held := make(chan result, 1)
	go func() {
		resp, err := client.Get(holdURL)
		if err != nil {
			held <- result{err: err}
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		held <- result{status: resp.StatusCode}
	}()
	select {
	case <-h.started:
	case <-time.After(3 * time.Second):
		t.Fatal("Hold 请求未进入 handler")
	}

	close(stop)
	start := time.Now()
	select {
	case <-done:
	case <-time.After(time.Second):
		close(h.release)
		t.Fatal("ShutdownTimeout 到期后 StartServer 未返回")
	}
	elapsed := time.Since(start)
	close(h.release)
	if elapsed < 40*time.Millisecond {
		t.Fatalf("StartServer 在 ShutdownTimeout 前返回: %v", elapsed)
	}
	select {
	case r := <-held:
		if r.err != nil || r.status != http.StatusOK {
			t.Errorf("在途请求在 handler 结束后应能完成: %+v", r)
		}
	case <-time.After(time.Second):
		t.Error("在途请求未在 handler 释放后完成")
	}
}
