// Command labherd-controller aggregates node state and serves the web console.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
	"github.com/forlwow/labherd/internal/common/logging"
	"github.com/forlwow/labherd/internal/common/version"
	"github.com/forlwow/labherd/internal/controller/api"
	"github.com/forlwow/labherd/internal/controller/registry"
	"github.com/forlwow/labherd/internal/controller/session"
	"github.com/forlwow/labherd/internal/controller/webui"
	"github.com/forlwow/labherd/internal/controller/workspace"
	"github.com/forlwow/labherd/web"
)

func main() {
	// 日志接收端关闭 stderr 管道时，写入失败不能终止服务。
	signal.Ignore(syscall.SIGPIPE)
	output := logging.New(os.Stderr)
	err := run(output)
	if err != nil {
		slog.Error("controller exited", "err", err)
	}
	output.Stop()
	if err != nil {
		os.Exit(1)
	}
}

func run(output io.Writer) error {
	listenAddr := flag.String("listen", ":9090", "gRPC listen address for agents")
	httpAddr := flag.String("http-listen", ":8080", "HTTP listen address for the web UI and API")
	lostTimeout := flag.Duration("lost-timeout", 10*time.Second, "mark a node lost after this long without messages")
	logLevel := flag.String("log-level", "info", "log level: debug, info, warn, error")
	showVersion := flag.Bool("version", false, "show version and exit")
	action := flag.String("workspace", "", "local maintenance: check, migrate, create-user, reset-password, disable-user, enable-user, grant-admin, revoke-admin")
	username := flag.String("username", "", "workspace account for maintenance")
	role := flag.String("role", "user", "new account role: user or viewer")
	flag.Parse()
	if *showVersion {
		fmt.Printf("labherd-controller: %s\n", version.Version)
		return nil
	}

	var level slog.Level
	if err := level.UnmarshalText([]byte(*logLevel)); err != nil {
		return fmt.Errorf("parse log level: %w", err)
	}
	log := slog.New(slog.NewTextHandler(output, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	var store *workspace.Store
	if *action == "check" {
		return checkWorkspace(os.Getenv("LABHERD_DATABASE_URL"))
	}
	if url := os.Getenv("LABHERD_DATABASE_URL"); url != "" || *action != "" {
		var err error
		store, err = openWorkspace(url)
		if err != nil {
			if *action != "" {
				return err
			}
			log.Error("workspace disabled", "err", err)
		} else {
			defer store.Close()
		}
	}
	if *action != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := store.Admin(ctx, *action, *username, *role, os.Stdin); err != nil {
			return err
		}
		fmt.Println("workspace command completed")
		return nil
	}

	ui, hasUI := web.Dist()
	pages := webui.Handler(ui, hasUI)
	if dir := os.Getenv("LABHERD_WEB_DIR"); dir != "" {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return fmt.Errorf("open web directory: %w", err)
		}
		defer func() { _ = root.Close() }()
		pages = webui.WithReleases(root, version.Version, ui)
	}

	// 两个端口都先监听：任何一个被占用时直接退出，而不是启动一半。
	grpcLis, err := net.Listen("tcp", *listenAddr)
	if err != nil {
		return fmt.Errorf("listen grpc: %w", err)
	}
	httpLis, err := net.Listen("tcp", *httpAddr)
	if err != nil {
		_ = grpcLis.Close()
		return fmt.Errorf("listen http: %w", err)
	}

	reg := registry.New(*lostTimeout)

	grpcSrv := grpc.NewServer()
	agentv1.RegisterAgentServiceServer(grpcSrv, session.NewServer(reg, log))
	defer grpcSrv.Stop()

	mux := http.NewServeMux()
	mux.Handle(workspace.Prefix, workspace.Handler(store, log, reg))
	mux.Handle("/api/", api.NewHandler(reg, log))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if store != nil {
			// 登录和项目编辑入口不能被其他页面嵌入。
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		}
		pages.ServeHTTP(w, r)
	})

	httpSrv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// HTTP 服务异常退出时取消 ctx，使整个进程退出，由 systemd 重启。
	go func() {
		if err := httpSrv.Serve(httpLis); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server failed", "err", err)
			stop()
		}
	}()

	go func() {
		<-ctx.Done()
		log.Info("shutting down")
		// 用 Stop 而不是 GracefulStop：Agent 会话是长连接，GracefulStop 会一直等待。
		grpcSrv.Stop()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()

	log.Info("controller started",
		"listen", grpcLis.Addr().String(),
		"http_listen", httpLis.Addr().String(),
		"web_ui", hasUI,
		"version", version.Version)

	if err := grpcSrv.Serve(grpcLis); err != nil {
		return fmt.Errorf("serve grpc: %w", err)
	}
	log.Info("controller stopped")
	return nil
}

func openWorkspace(url string) (*workspace.Store, error) {
	return workspace.Open(url, os.Getenv("LABHERD_SESSION_TTL"), os.Getenv("LABHERD_PREVIEW_TTL"))
}

func checkWorkspace(url string) error {
	if url == "" {
		fmt.Println("disabled")
		return nil
	}
	status := "unavailable"
	if store, err := openWorkspace(url); err == nil {
		defer store.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		status = store.Check(ctx)
	}
	fmt.Println(status)
	if status != "ready" {
		return errors.New("workspace check failed")
	}
	return nil
}
