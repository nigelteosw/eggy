package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

func testDoor(t *testing.T) *frontDoor {
	t.Helper()
	door := newFrontDoor(slog.New(slog.DiscardHandler))
	door.grace, door.drain, door.hold = 50*time.Millisecond, time.Second, 2*time.Second
	if err := door.listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = door.close() })
	return door
}

func say(text string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, text) })
}

func get(t *testing.T, door *frontDoor, path string) (int, string, http.Header) {
	t.Helper()
	response, err := http.Get("http://" + door.addr() + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body), response.Header
}

// The point of the front door: a request that arrives while Eggy is between
// one App and the next is neither refused nor failed, but answered by the next.
func TestFrontDoorHoldsRequestsAcrossARestart(t *testing.T) {
	door := testDoor(t)
	door.install(say("first"))
	if _, body, _ := get(t, door, "/"); body != "first" {
		t.Fatalf("body=%q", body)
	}
	door.retire()
	answered := make(chan string, 1)
	go func() {
		_, body, _ := get(t, door, "/")
		answered <- body
	}()
	select {
	case body := <-answered:
		t.Fatalf("answered %q with no handler installed", body)
	case <-time.After(100 * time.Millisecond):
	}
	door.install(say("second"))
	select {
	case body := <-answered:
		if body != "second" {
			t.Fatalf("body=%q, want the next handler's answer", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("held request was never released")
	}
}

func TestFrontDoorAnswersUnavailableWhenARestartRunsLong(t *testing.T) {
	door := testDoor(t)
	door.hold = 50 * time.Millisecond
	status, _, header := get(t, door, "/api/session")
	if status != http.StatusServiceUnavailable || header.Get("Retry-After") == "" {
		t.Fatalf("status=%d Retry-After=%q", status, header.Get("Retry-After"))
	}
}

// Liveness is the process, not the App: it must not wait out a restart.
func TestFrontDoorReportsLiveWhileRestarting(t *testing.T) {
	door := testDoor(t)
	door.hold = time.Minute
	done := make(chan int, 1)
	go func() {
		status, _, _ := get(t, door, "/healthz")
		done <- status
	}()
	select {
	case status := <-done:
		if status != http.StatusOK {
			t.Fatalf("healthz=%d", status)
		}
	case <-time.After(time.Second):
		t.Fatal("healthz waited for the restart")
	}
}

// The request that asked for the restart is still owed its response.
func TestFrontDoorRetireWaitsForInFlightRequests(t *testing.T) {
	door := testDoor(t)
	door.grace = time.Second
	started, release := make(chan struct{}), make(chan struct{})
	door.install(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "saved")
	}))
	answered := make(chan string, 1)
	go func() {
		_, body, _ := get(t, door, "/")
		answered <- body
	}()
	<-started
	retired := make(chan struct{})
	go func() { door.retire(); close(retired) }()
	select {
	case <-retired:
		t.Fatal("retire returned while a request was still in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if body := <-answered; body != "saved" {
		t.Fatalf("body=%q", body)
	}
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("retire did not return once the request finished")
	}
}

// A chat stream never ends on its own. Before the front door, one open chat
// tab made every restart's graceful shutdown time out, and that error ended
// the process: the container restart a config reload was meant to avoid.
func TestFrontDoorRetireEndsLongLivedStreams(t *testing.T) {
	door := testDoor(t)
	streaming := make(chan struct{})
	door.install(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(streaming)
		<-r.Context().Done()
	}))
	response, err := http.Get("http://" + door.addr() + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	<-streaming
	retired := make(chan struct{})
	go func() { door.retire(); close(retired) }()
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("retire waited on a stream that never ends by itself")
	}
	if _, err := io.ReadAll(response.Body); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("stream ended with %v", err)
	}
}

func TestFrontDoorKeepsItsListenerForTheSameAddress(t *testing.T) {
	door := testDoor(t)
	before := door.addr()
	if err := door.listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	if door.addr() != before {
		t.Fatalf("rebound %s -> %s for an unchanged address", before, door.addr())
	}
}

func TestFrontDoorRebindsWhenTheAddressChanges(t *testing.T) {
	door := testDoor(t)
	door.install(say("ok"))
	before := door.addr()
	if err := door.listen("localhost:0"); err != nil {
		t.Fatal(err)
	}
	if door.addr() == before {
		t.Fatal("kept the old listener for a changed address")
	}
	if _, body, _ := get(t, door, "/"); body != "ok" {
		t.Fatalf("body=%q", body)
	}
}

func TestFrontDoorReportsABindFailure(t *testing.T) {
	door := testDoor(t)
	other := newFrontDoor(slog.New(slog.DiscardHandler))
	err := other.listen(door.addr())
	if err == nil || !strings.Contains(err.Error(), "listen") {
		t.Fatalf("err=%v, want a listen error", err)
	}
}

func TestFrontDoorCloseEndsStreams(t *testing.T) {
	door := newFrontDoor(slog.New(slog.DiscardHandler))
	door.grace, door.drain = 50*time.Millisecond, time.Second
	if err := door.listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	streaming := make(chan struct{})
	door.install(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(streaming)
		<-r.Context().Done()
	}))
	response, err := http.Get("http://" + door.addr())
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	<-streaming
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	closed := make(chan error, 1)
	go func() { closed <- door.close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("close: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("close hung on an open stream")
	}
}
