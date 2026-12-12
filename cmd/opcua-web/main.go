package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"opcua-ai-studio/internal/recorder"
	"opcua-ai-studio/internal/service"
	"opcua-ai-studio/internal/web"
)

var version = "1.1.7"

func main() {
	port := flag.Int("port", 8787, "本机 Web 端口，0 表示自动选择空闲端口")
	noBrowser := flag.Bool("no-browser", false, "启动服务并打印地址，跳过浏览器启动")
	recordDir := flag.String("record-dir", "", "通信记录目录，默认使用用户配置目录")
	showVersion := flag.Bool("version", false, "显示版本")
	flag.Parse()
	if flag.NArg() != 0 || *port < 0 || *port > 65535 {
		flag.Usage()
		os.Exit(2)
	}
	if *showVersion {
		fmt.Println(version)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *port, *noBrowser, *recordDir); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, port int, noBrowser bool, recordDir string) (err error) {
	listener, err := listenHTTP(port)
	if err != nil {
		return err
	}
	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		_ = listener.Close()
		return fmt.Errorf("监听器返回非 TCP 地址: %T", listener.Addr())
	}
	actualPort := tcpAddr.Port
	host := listener.Addr().String()
	url := "http://" + host + "/"
	controller := service.New(service.Options{RecordDir: recordDir, RecordProfile: recorder.ProfileWebServer})
	defer func() { err = errors.Join(err, controller.Close()) }()
	handler := web.NewVersion(controller, host, version)
	defer func() { err = errors.Join(err, handler.CloseWindows()) }()
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       time.Minute,
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	fmt.Printf("OPC UA AI Studio Web %s\n请求端口：%d\n实际端口：%d\n浏览器访问 %s\n", version, port, actualPort, url)
	if !noBrowser && runtime.GOOS == "linux" && (os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "") {
		go openBrowser(url)
	}
	select {
	case err = <-served:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return errors.Join(err, server.Close())
		}
		return nil
	}
}

const maxHTTPPortAttempts = 100

func listenHTTP(port int) (net.Listener, error) {
	return listenHTTPWith(port, net.Listen)
}

func listenHTTPWith(port int, listen func(network, address string) (net.Listener, error)) (net.Listener, error) {
	if port < 0 || port > 65535 {
		return nil, fmt.Errorf("无效的本机 Web 端口 %d，有效范围为 0-65535", port)
	}
	if listen == nil {
		return nil, errors.New("监听函数不能为空")
	}

	attempts := 1
	if port > 0 {
		attempts = maxHTTPPortAttempts
		if remaining := 65536 - port; attempts > remaining {
			attempts = remaining
		}
	}

	var lastErr error
	for offset := 0; offset < attempts; offset++ {
		candidate := port + offset
		address := net.JoinHostPort("127.0.0.1", strconv.Itoa(candidate))
		listener, err := listen("tcp4", address)
		if err == nil {
			if listener == nil {
				return nil, fmt.Errorf("监听 %s 返回空 listener", address)
			}
			return listener, nil
		}
		if !isAddressInUse(err) {
			return nil, fmt.Errorf("无法监听 %s: %w", address, err)
		}
		lastErr = err
	}

	if port == 0 {
		return nil, fmt.Errorf("系统自动分配本机 Web 端口失败: %w", lastErr)
	}
	lastPort := port + attempts - 1
	return nil, fmt.Errorf(
		"本机 Web 端口 %d-%d 均已被占用（尝试 %d 个端口）: %w；请使用 -port 指定其他起始端口，或使用 -port 0 自动分配",
		port, lastPort, attempts, lastErr,
	)
}

func isAddressInUse(err error) bool {
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	if runtime.GOOS == "windows" {
		// Winsock reports WSAEADDRINUSE (10048); syscall.EADDRINUSE on Windows
		// is a separate Go-invented POSIX compatibility value.
		var errno syscall.Errno
		return errors.As(err, &errno) && errno == syscall.Errno(10048)
	}
	return false
}

func openBrowser(url string) {
	if path, err := exec.LookPath("xdg-open"); err == nil {
		if exec.Command(path, url).Run() == nil {
			return
		}
	}
	if path, err := exec.LookPath("gio"); err == nil {
		if exec.Command(path, "open", url).Run() == nil {
			return
		}
	}
	log.Printf("无法自动打开默认浏览器，请访问 %s", url)
}
