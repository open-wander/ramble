package server

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"

	"rmbl/internal/services/logger"
	"rmbl/internal/testutil/logtest"
)

func TestReportPanics(t *testing.T) {
	tr := useSentryCapture(t)
	var buf bytes.Buffer
	l := logger.NewJSON(&buf)

	f := reportPanics(l, "maintenance", func(context.Context) error { panic(panicSecret) })
	err := f(context.Background())
	if err == nil || !strings.Contains(err.Error(), "maintenance: panic") {
		t.Errorf("err = %v, want a maintenance panic error", err)
	}
	lines := logtest.Lines(t, &buf)
	if len(lines) != 1 || lines[0]["msg"] != "job.panic" || lines[0]["job"] != "maintenance" || lines[0]["level"] != "ERROR" {
		t.Fatalf("unexpected log lines: %s", buf.String())
	}
	if s, _ := lines[0]["stack"].(string); !strings.Contains(s, "panic") {
		t.Errorf("stack missing: %q", s)
	}
	tr.mu.Lock()
	n := len(tr.events)
	tr.mu.Unlock()
	if n != 1 {
		t.Errorf("captured %d sentry events, want 1", n)
	}

	// Without a panic the wrapper is transparent.
	want := errors.New("plain")
	if got := reportPanics(l, "x", func(context.Context) error { return want })(context.Background()); got != want {
		t.Errorf("err = %v, want %v", got, want)
	}
}

func TestServeShutsDownOnCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	started := make(chan struct{})
	release := make(chan struct{})
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/slow", func(c *fiber.Ctx) error {
		close(started)
		<-release
		return c.SendString("done")
	})

	var buf bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, app, addr, logger.NewJSON(&buf)) }()

	// Wait for the listener.
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("server never listened")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// An in-flight request finishes after the shutdown starts.
	resc := make(chan *http.Response, 1)
	go func() {
		resp, err := http.Get("http://" + addr + "/slow")
		if err != nil {
			t.Error(err)
			resc <- nil
			return
		}
		resc <- resp
	}()
	<-started
	cancel()
	time.Sleep(50 * time.Millisecond)
	close(release)

	if resp := <-resc; resp == nil || resp.StatusCode != 200 {
		t.Errorf("in-flight request did not complete: %v", resp)
	} else {
		_ = resp.Body.Close()
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve returned %v, want nil", err)
		}
	case <-time.After(shutdownTimeout + 2*time.Second):
		t.Fatal("serve did not return after cancel")
	}
	if !strings.Contains(buf.String(), `"msg":"server.shutting_down"`) {
		t.Errorf("no server.shutting_down line: %s", buf.String())
	}
}

func TestServeReturnsListenError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	var buf bytes.Buffer
	err = serve(context.Background(), app, ln.Addr().String(), logger.NewJSON(&buf))
	if err == nil {
		t.Fatal("serve on a busy port returned nil")
	}
}
