// Command webgate: the assistant's page in the browser, passkey sign-in included (devices/web).
// The assistant (JARVIS_BOARD=web, JARVIS_AUDIO=<-core address>) connects to it.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"echo-assistant/internal/store"
	"echo-assistant/internal/webgate"
)

// listenCore: whoever connects there is the assistant. With a socket the directory and the group decide
// who may (devices/web/server).
func listenCore(addr string) (net.Listener, error) {
	if !strings.HasPrefix(addr, "/") {
		return net.Listen("tcp", addr)
	}
	os.Remove(addr) // left by a killed one
	l, err := net.Listen("unix", addr)
	if err != nil {
		return nil, err
	}
	return l, os.Chmod(addr, 0o660)
}

func main() {
	listen := flag.String("listen", "127.0.0.1:8140", "address for the reverse proxy")
	core := flag.String("core", "127.0.0.1:47160", "address for the assistant, host:port or a Unix socket's path; never reachable from outside")
	origin := flag.String("origin", "http://localhost:8140", "the page's address in the browser")
	state := flag.String("state", "", "directory for passkeys and sessions")
	web := flag.String("web", "../devices/web/static", "the page's files")
	hud := flag.String("hud", "../devices/android/shared/src/main/assets", "the HUD's files")
	logCode := flag.Bool("log-code", false, "write sign-in codes to the log instead of sending them")
	owner := flag.String("owner", "", "with -log-code: the people id that signs up while no assistant is connected")
	flag.Parse()
	if *state == "" {
		log.Fatal("[Gate] -state is missing")
	}
	store.Dir = *state
	s, err := webgate.New(webgate.Options{Origin: *origin, WebDir: *web, HUDDir: *hud, LogCode: *logCode, Owner: *owner})
	if err != nil {
		log.Fatalf("[Gate] %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	l, err := listenCore(*core)
	if err != nil {
		log.Fatalf("[Gate] %v", err)
	}
	go func() {
		if err := s.ServeCore(l); ctx.Err() == nil {
			log.Fatalf("[Gate] %v", err)
		}
	}()
	go s.Watch(ctx)
	srv := &http.Server{Addr: *listen, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		MaxHeaderBytes: 32 << 10}
	go func() {
		<-ctx.Done()
		l.Close()
		srv.Close()
	}()
	log.Printf("[Gate] %s on %s, the assistant on %s", *origin, *listen, *core)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("[Gate] %v", err)
	}
}
