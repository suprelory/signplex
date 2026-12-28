package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"signplex/internal/api"
	"signplex/internal/checkin"
	"signplex/internal/diagnostics"
	"signplex/internal/historycleanup"
	"signplex/internal/newapi"
	"signplex/internal/notification"
	"signplex/internal/service"
	"signplex/internal/store"
	"signplex/internal/update"
)

var version = "dev"

const usage = `SignPlex · 自动签到管理面板

  signplex              启动 Web 面板和签到调度器
  signplex healthcheck  检查本机服务是否就绪
  signplex help         显示使用说明
  signplex version      显示版本

默认访问 http://127.0.0.1:8080
SIGNPLEX_LISTEN           监听地址，默认 127.0.0.1:8080
SIGNPLEX_ADMIN_TOKEN      管理令牌，非回环监听或配置可信反代时必填
SIGNPLEX_TRUSTED_PROXIES  可信反向代理的 IP 或 CIDR，逗号分隔，默认不信任
SIGNPLEX_SECURE_COOKIE    强制管理会话 Cookie 使用 Secure，默认 false
SIGNPLEX_DATA_DIR         SQLite 和主密钥的数据目录
SIGNPLEX_KEY_FILE         独立的主密钥路径
SIGNPLEX_LOG_LEVEL        日志级别，默认 WARN
SIGNPLEX_ACCESS_LOG       独立输出 HTTP 访问日志，默认 false
SIGNPLEX_UPDATE_CHECK     自动检查版本更新，默认 true
HTTPS_PROXY / NO_PROXY    更新检查等默认 HTTPS 请求使用的代理和直连列表`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := entry(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func entry(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 1 {
		switch args[0] {
		case "help", "-h", "--help":
			fmt.Fprintln(out, usage)
			return 0
		case "version", "--version":
			fmt.Fprintln(out, version)
			return 0
		case "healthcheck":
			if !healthcheck(ctx, listenAddress()) {
				fmt.Fprintln(stderr, "SignPlex 未就绪")
				return 1
			}
			return 0
		}
	}
	if len(args) != 0 {
		fmt.Fprintln(stderr, "未知参数。请运行 signplex help，站点和账号可在 Web 面板中配置。")
		return 2
	}
	if err := serve(ctx, out, stderr); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func listenAddress() string {
	if addr := os.Getenv("SIGNPLEX_LISTEN"); addr != "" {
		return addr
	}
	return "127.0.0.1:8080"
}

func serve(ctx context.Context, out, stderr io.Writer) error {
	ln, err := net.Listen("tcp", listenAddress())
	if err != nil {
		return err
	}
	defer ln.Close()
	token := os.Getenv("SIGNPLEX_ADMIN_TOKEN")
	if !ln.Addr().(*net.TCPAddr).IP.IsLoopback() && token == "" {
		return errors.New("非回环监听需要设置 SIGNPLEX_ADMIN_TOKEN")
	}
	dir := os.Getenv("SIGNPLEX_DATA_DIR")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(base, "SignPlex")
	}
	level := slog.LevelWarn
	if raw := os.Getenv("SIGNPLEX_LOG_LEVEL"); raw != "" {
		if err := level.UnmarshalText([]byte(raw)); err != nil {
			return errors.New("SIGNPLEX_LOG_LEVEL 无效")
		}
	}
	autoUpdateCheck, err := parseBoolEnv("SIGNPLEX_UPDATE_CHECK", true)
	if err != nil {
		return err
	}
	httpOpts, err := httpOptions(stderr)
	if err != nil {
		return err
	}
	if len(httpOpts.TrustedProxies) > 0 && token == "" {
		return errors.New("使用可信反向代理需要设置 SIGNPLEX_ADMIN_TOKEN")
	}
	db, err := store.Open(ctx, dir, os.Getenv("SIGNPLEX_KEY_FILE"), true)
	if err != nil {
		return err
	}
	defer db.Close()
	startedAt := time.Now()
	config := service.Config{
		Store:            db,
		Logger:           slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: level})),
		CleanupWake:      make(service.Wakeup, 1),
		NotificationWake: make(service.Wakeup, 1),
		Version:          version,
		StartedAt:        startedAt,
		UpdateChecker: update.NewChecker(update.Options{
			Version:   version,
			StartedAt: startedAt,
			AutoCheck: autoUpdateCheck,
		}),
	}
	lifetime, cancel := context.WithCancel(ctx)
	defer cancel()
	runner := checkin.Runner{
		Config:  config,
		Client:  newapi.New(nil, config.UserAgent),
		Batches: checkin.NewBatches(lifetime),
	}
	srv := &http.Server{
		Handler:           api.NewWithOptions(runner, token, httpOpts),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 90 * time.Second,
		BaseContext: func(net.Listener) context.Context { return lifetime },
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	scheduled := make(chan struct{})
	go func() { defer close(scheduled); scheduleDue(lifetime, runner) }()
	refreshed := make(chan struct{})
	cleaned := make(chan struct{})
	go func() {
		defer close(cleaned)
		historycleanup.Manager{Config: config}.Run(lifetime)
	}()
	notified := make(chan struct{})
	go func() {
		defer close(notified)
		worker := notification.Worker{Manager: notification.Manager{Config: config}}
		worker.Run(lifetime)
	}()
	go func() {
		defer close(refreshed)
		scanEveryMinute(lifetime, func() error { return config.RefreshDue(lifetime) }, runner.Logger, "scheduled session refresh failed")
	}()
	fmt.Fprintf(out, "SignPlex · http://%s\n", ln.Addr())
	select {
	case err = <-served:
	case <-ctx.Done():
	}
	cancel()
	// Allow an already accepted token rotation to finish its bounded local commit.
	shutdown, stop := context.WithTimeout(context.Background(), 35*time.Second)
	defer stop()
	if e := srv.Shutdown(shutdown); e != nil {
		_ = srv.Close()
		err = e
	}
	<-scheduled
	<-refreshed
	<-notified
	<-cleaned
	// Manual batches stop at their next step. Runs left in progress resume through the scheduler after a restart.
	runner.Batches.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func parseBoolEnv(key string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	switch strings.ToLower(raw) {
	case "1", "true", "on", "yes":
		return true, nil
	case "0", "false", "off", "no":
		return false, nil
	default:
		return false, fmt.Errorf("%s 无效", key)
	}
}

// Scan on startup to recover due work, then once a minute. Batches never overlap here.
func scheduleDue(ctx context.Context, runner checkin.Runner) {
	scanEveryMinute(ctx, func() error { _, err := runner.Execute(ctx, "", "", true); return err }, runner.Logger, "scheduled check-in failed")
}

func scanEveryMinute(ctx context.Context, scan func() error, logger *slog.Logger, message string) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := scan(); err != nil && ctx.Err() == nil {
			logger.ErrorContext(ctx, message, diagnostics.Error(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
