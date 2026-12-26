package app

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDrainHTTPWaitsForInFlightRequests(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "finished")
	})}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()

	type result struct {
		body string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/slow")
		if err != nil {
			done <- result{err: err}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		done <- result{body: string(b)}
	}()
	<-started

	drained := make(chan error, 1)
	go func() { drained <- drain(srv, nil, 5*time.Second) }()

	select {
	case err := <-drained:
		t.Fatalf("drain returned while a request was in flight: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)

	if got := <-done; got.err != nil || got.body != "finished" {
		t.Errorf("in-flight request = %q, %v; want it to complete", got.body, got.err)
	}
	if err := <-drained; err != nil {
		t.Errorf("drain returned %v", err)
	}
	if _, err := http.Get("http://" + ln.Addr().String() + "/after"); err == nil {
		t.Error("the server kept accepting after the drain")
	}
}

func TestDrainHTTPGivesUpPastTheTimeout(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
	})}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	go func() {
		if resp, err := http.Get("http://" + ln.Addr().String() + "/stuck"); err == nil {
			resp.Body.Close()
		}
	}()
	<-started

	if err := drain(srv, nil, 50*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("drain error = %v, want the deadline to expire", err)
	}
}

func TestDrainRunsTheStopBeforeItWaits(t *testing.T) {
	srv := &http.Server{}
	var order []string
	if err := drain(srv, func() { order = append(order, "stopping") }, time.Second); err != nil {
		t.Fatal(err)
	}
	if len(order) != 1 {
		t.Errorf("stopping ran %d times", len(order))
	}
}

func TestResolveHealthAddr(t *testing.T) {
	const envKey = "NOTES_SERVER_BIND_ADDRESS"
	a := &App[struct{}]{Name: "notes", Port: "8455"}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "notes.toml")
	if err := os.WriteFile(cfgPath, []byte("[server]\nbind_address = \"127.0.0.1:9999\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		env    string
		config string
		want   string
	}{
		{"env wins over config", "127.0.0.1:8080", cfgPath, "127.0.0.1:8080"},
		{"env wildcard rewritten to loopback", "0.0.0.0:8080", "", "127.0.0.1:8080"},
		{"env ipv6 wildcard rewritten", "[::]:8080", "", "127.0.0.1:8080"},
		{"config fallback when env empty", "", cfgPath, "127.0.0.1:9999"},
		{"default when env and config empty", "", "", "127.0.0.1:8455"},
		{"missing config falls back to default", "", filepath.Join(dir, "nope.toml"), "127.0.0.1:8455"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envKey, tc.env)
			if got := a.healthAddr(tc.config); got != tc.want {
				t.Errorf("healthAddr(%q) with env %q = %q, want %q", tc.config, tc.env, got, tc.want)
			}
		})
	}
}

func TestInContainerReadsTheImagesOwnVariable(t *testing.T) {
	t.Setenv("NOTES_CONTAINER", "")
	if InContainer("notes") {
		t.Error("InContainer = true with the variable unset")
	}
	t.Setenv("NOTES_CONTAINER", "1")
	if !InContainer("notes") {
		t.Error("InContainer = false with the variable set")
	}
}

func TestTheHelpListsTheCommandsAndTheHealthCheck(t *testing.T) {
	var out bytes.Buffer
	flag.CommandLine.SetOutput(&out)
	t.Cleanup(func() { flag.CommandLine.SetOutput(nil) })
	a := &App[struct{}]{Name: "notes", Commands: []Command{{Usage: "index rebuild <folder>", Help: "rebuild an index"}}}
	a.Usage()
	want := "usage: notes [flags]\n" +
		"       notes index rebuild <folder>   rebuild an index\n" +
		"       notes healthcheck [flags]      exit 0 when the local notes answers\n\n"
	if !strings.HasPrefix(out.String(), want) {
		t.Errorf("-h prints %q, want %q", out.String(), want)
	}
}

func TestTheVersionLineNamesTheArtifact(t *testing.T) {
	for b, want := range map[Build]string{
		{Version: "v1.2.3"}:                                     "notes v1.2.3",
		{Version: "v1.2.3", Package: "source"}:                  "notes v1.2.3",
		{Version: "v1.2.3", Package: "flatpak"}:                 "notes v1.2.3 (flatpak)",
		{Version: "v1.2.3", Package: "docker", Variant: "cuda"}: "notes v1.2.3 (docker, cuda)",
	} {
		if got := b.Line("notes"); got != want {
			t.Errorf("%+v: %q, want %q", b, got, want)
		}
	}
}
