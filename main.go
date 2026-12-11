package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

//go:embed web
var webContent embed.FS

func main() {
	if err := runCLI(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "RollRock:", err)
		os.Exit(1)
	}
}

func runCLI(args []string) (runErr error) {
	if len(args) > 0 && args[0] == "bench" {
		return runLedgerBenchmark(args[1:], os.Stdout)
	}
	if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
	}
	flags := flag.NewFlagSet("rollrock", flag.ContinueOnError)
	addr := flags.String("addr", "127.0.0.1:8080", "Loopback address and port (port 0 selects an available port)")
	data := flags.String("data", filepath.Join(".local", "data"), "Private local state directory")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional argument; use serve or bench")
	}
	listenAddr, err := loopbackAddress(*addr)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("open local listener: %w", err)
	}
	defer listener.Close()
	engine, err := OpenEngine(*data)
	if err != nil {
		return fmt.Errorf("open local business state: %w", err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close local business state: %w", err))
		}
	}()
	accounts, err := OpenAuthStore(*data, 0)
	if err != nil {
		return fmt.Errorf("open local accounts: %w", err)
	}
	defer func() {
		if err := accounts.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close local accounts: %w", err))
		}
	}()
	bootstrap := ""
	if !accounts.Initialized() {
		bootstrap, err = newBootstrapCode()
		if err != nil {
			return fmt.Errorf("create local setup code: %w", err)
		}
	}
	assets, err := fs.Sub(webContent, "web")
	if err != nil {
		return err
	}
	actualAddr := listener.Addr().String()
	handler, err := NewHTTPServer(engine, accounts, assets, ServerOptions{
		BootstrapCode: bootstrap,
		AllowedHost:   actualAddr,
	})
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	fmt.Printf("RollRock local workspace: http://%s\n", actualAddr)
	fmt.Println("Storage: private local files; no external services or accounts are contacted.")
	if bootstrap != "" {
		fmt.Printf("First-run setup code: %s\n", bootstrap)
		fmt.Println("Use this process-specific code once to create a made-up local administrator account.")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	finished := make(chan error, 1)
	go func() { finished <- server.Serve(listener) }()
	select {
	case err := <-finished:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return fmt.Errorf("stop local HTTP server: %w", err)
		}
		err := <-finished
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

func loopbackAddress(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", fmt.Errorf("address must include a loopback host and port: %w", err)
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", errors.New("this local workspace only accepts loopback addresses")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 0 || number > 65535 {
		return "", errors.New("port must be an integer between zero and the maximum TCP port")
	}
	return net.JoinHostPort(ip.String(), port), nil
}

func newBootstrapCode() (string, error) {
	var material [32]byte
	if _, err := rand.Read(material[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(material[:]), nil
}
