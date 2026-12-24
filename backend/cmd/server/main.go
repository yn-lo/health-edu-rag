// Package main 是 HTTP Server 入口。
// 加载配置、初始化应用、启动 HTTP 服务器，处理 SIGTERM 优雅关闭。
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"health-edu-rag/internal/config"
	"health-edu-rag/internal/di"
)

const readHeaderTimeout = 5 * time.Second

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("load config failed", "err", err)
		panic(err)
	}
	if err := config.ValidateSecrets(cfg); err != nil {
		slog.Error("security config invalid", "err", err)
		panic(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 启动时自动应用数据库 schema + 种子（幂等：内容哈希未变则跳过）。
	// env=development 时额外加载 seed.dev.sql 测试数据；生产环境数据库保持干净。
	if err := di.ApplySchema(ctx, cfg.Postgres.DSN, cfg.Env, cfg.Seed.AdminPassword); err != nil {
		slog.Error("run schema apply failed", "err", err)
		panic(err)
	}

	app, err := di.NewApp(ctx, cfg)
	if err != nil {
		slog.Error("init app failed", "err", err)
		panic(err)
	}
	defer app.Infra.Close()

	r := di.NewHTTPHandler(app)

	srv := &http.Server{
		Addr:              ":" + strconv.Itoa(cfg.Server.Port),
		Handler:           r,
		ReadTimeout:       cfg.Server.ReadTimeout,
		ReadHeaderTimeout: readHeaderTimeout, // slowloris 防护（显式短超时）
		// WriteTimeout=0 禁用 server 级写超时——SSE 流式响应可能持续数分钟，
		// server 级 WriteTimeout 会在 deadline 到期时截断每个 chunk flush（R7-4 修复）。
		// 超时控制由各 handler 的 ctx deadline 负责（chat 流式有 chatPendingLockTTL 5min + 应用层 deadline）。
		WriteTimeout: 0,
	}

	go func() {
		slog.Info("http server starting", "port", cfg.Server.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server error", "err", err)
			panic(err)
		}
	}()

	<-ctx.Done()
	slog.Info("shutdown signal received, gracefully stopping...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("graceful shutdown failed", "err", err)
	}
	slog.Info("server stopped")
}
