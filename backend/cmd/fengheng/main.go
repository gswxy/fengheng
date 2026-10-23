// fengheng 是主守护进程入口（以应用包用户运行）。
//
// 环境变量（由 cmd/main 生命周期脚本注入）：
//
//	FH_ETC   配置目录（TRIM_PKGETC）
//	FH_VAR   数据目录（TRIM_PKGVAR）
//	FH_UI    静态资源目录（TRIM_APPDEST/app/ui）
//	FH_PORT  监听端口（默认 8307）
//	FH_DEMO  非空时进入演示模式（模拟数据，无真实硬件访问）
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"fengheng/internal/app"
	"fengheng/internal/cfg"
	"fengheng/internal/httpapi"
	"fengheng/internal/store"
)

func main() {
	port := envOr("FH_PORT", "8307")
	demo := os.Getenv("FH_DEMO") != ""
	flag.Parse()

	logger := log.New(os.Stdout, "fengheng ", log.LstdFlags)
	etc := envOr("FH_ETC", "./etc")
	vardir := envOr("FH_VAR", "./var")
	ui := envOr("FH_UI", "")

	paths := app.Paths{
		Config:    filepath.Join(etc, "config.json"),
		State:     filepath.Join(vardir, "state.json"),
		DB:        filepath.Join(vardir, "fengheng.db"),
		StaticDir: ui,
		SockPath:  envOr("FH_SOCK", "/var/run/fengheng/guard.sock"),
	}

	conf, err := cfg.Load(paths.Config)
	if err != nil {
		logger.Printf("配置加载: %v", err)
	}
	state := cfg.LoadRuntimeState(paths.State)
	if demo {
		logger.Printf("以演示模式运行（模拟数据，不访问真实硬件）")
	}
	db, err := store.Open(paths.DB)
	if err != nil {
		logger.Fatalf("数据库打开失败: %v", err)
	}

	application := app.New(conf, state, paths, db, logger, demo)
	application.Start()

	// 恢复上次会话的审计结果。
	if b, ok := db.MetaGet("last_audit"); ok {
		_ = application.RestoreAuditJSON(b)
	}

	api := httpapi.New(application, db, paths.StaticDir)
	srv := &http.Server{Addr: ":" + port, Handler: api.Handler()}
	go func() {
		logger.Printf("HTTP 服务启动于 :%s", port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Fatalf("HTTP 服务失败: %v", err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	logger.Printf("收到停止信号，正在优雅退出…")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	application.Shutdown()
	_ = db.Close()
	logger.Printf("已退出")
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
