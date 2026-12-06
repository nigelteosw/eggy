package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

// frontDoor is the one HTTP server eggyd runs for the life of the process.
// Each App, safe mode and setup mode is a stage installed behind it in turn,
// and a restart swaps the stage while the listener stays open.
//
// Before this, every mode owned its own server and a restart closed the port
// until the next App bound it again: the panel, the Telegram webhook and the
// platform's proxy all saw Eggy as down for as long as NewApp took. Worse, a
// graceful shutdown waited on every open request, and a chat tab's event
// stream never finishes by itself, so the shutdown timed out and its error
// ended the process -- the container restart a config reload exists to avoid.
//
// Between stages a request is held until the next one is installed, and only
// answered 503 if that takes longer than hold. /healthz is answered at once:
// liveness is the process, and the process is fine.
type frontDoor struct {
	logger *slog.Logger
	// grace is how long a retiring stage's requests may finish on their own;
	// after it their contexts are cancelled, which is what ends a stream.
	// drain bounds the wait after that, for a handler that ignores its context.
	grace, drain, hold time.Duration

	mu      sync.Mutex
	stage   *stage
	arrived chan struct{} // closed when the next stage is installed
	server  *http.Server
	bound   string // the address as requested, to compare against the next
	actual  string // the address the listener holds
	errs    chan error
}

// stage is one installed handler and the requests it is serving.
type stage struct {
	handler http.Handler
	ctx     context.Context
	cancel  context.CancelFunc
	active  int
	retired bool
	idle    chan struct{} // closed once retired with no active requests
}

func newFrontDoor(logger *slog.Logger) *frontDoor {
	return &frontDoor{
		logger: logger, grace: 5 * time.Second, drain: 10 * time.Second, hold: 30 * time.Second,
		arrived: make(chan struct{}), errs: make(chan error, 1),
	}
}

// listen binds address unless the door already listens there. A changed
// address opens the new listener first and lets the old server finish in the
// background, so a bad address fails here and leaves the old one serving.
func (d *frontDoor) listen(address string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.server != nil && d.bound == address {
		return nil
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", address, err)
	}
	server := newServer(address, d)
	old := d.server
	d.server, d.bound, d.actual = server, address, listener.Addr().String()
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			select {
			case d.errs <- err:
			default:
			}
		}
	}()
	d.logger.Info("eggyd listening", "address", listener.Addr().String())
	if old != nil {
		go func() { _ = shutdown(old) }()
	}
	return nil
}

// addr is the address actually bound, which differs from the requested one
// for port 0.
func (d *frontDoor) addr() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.actual
}

// failed reports a listener that stopped serving after it was bound.
func (d *frontDoor) failed() <-chan error { return d.errs }

// install makes handler the stage every request goes to, releasing any
// request held since the last retire.
func (d *frontDoor) install(handler http.Handler) {
	ctx, cancel := context.WithCancel(context.Background())
	d.mu.Lock()
	defer d.mu.Unlock()
	waiting := d.stage == nil
	d.stage = &stage{handler: handler, ctx: ctx, cancel: cancel, idle: make(chan struct{})}
	if waiting {
		close(d.arrived)
	}
}

// retire takes the current stage out of service: new requests are held for
// the next one, and retire returns once the requests it was serving are done,
// cancelling them after grace and giving up on them after drain.
func (d *frontDoor) retire() {
	d.mu.Lock()
	current := d.stage
	if current == nil {
		d.mu.Unlock()
		return
	}
	d.stage, d.arrived = nil, make(chan struct{})
	current.retired = true
	if current.active == 0 {
		close(current.idle)
	}
	d.mu.Unlock()
	defer current.cancel()
	select {
	case <-current.idle:
		return
	case <-time.After(d.grace):
	}
	current.cancel()
	select {
	case <-current.idle:
	case <-time.After(d.drain):
		d.logger.Warn("requests still running after their stage was retired; continuing without them")
	}
}

// close retires the stage and shuts the server down, for the end of the
// process.
func (d *frontDoor) close() error {
	d.retire()
	d.mu.Lock()
	server := d.server
	d.server = nil
	d.mu.Unlock()
	if server == nil {
		return nil
	}
	return shutdown(server)
}

func (d *frontDoor) enter() (*stage, <-chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stage == nil {
		return nil, d.arrived
	}
	d.stage.active++
	return d.stage, nil
}

func (d *frontDoor) leave(s *stage) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s.active--
	if s.retired && s.active == 0 {
		close(s.idle)
	}
}

func (d *frontDoor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var timeout <-chan time.Time
	for {
		current, arrived := d.enter()
		if current != nil {
			defer d.leave(current)
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			stop := context.AfterFunc(current.ctx, cancel)
			defer stop()
			current.handler.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if r.URL.Path == "/healthz" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("ok\n"))
			return
		}
		if timeout == nil {
			timer := time.NewTimer(d.hold)
			defer timer.Stop()
			timeout = timer.C
		}
		select {
		case <-arrived:
		case <-timeout:
			w.Header().Set("Retry-After", "5")
			http.Error(w, "Eggy is restarting", http.StatusServiceUnavailable)
			return
		case <-r.Context().Done():
			return
		}
	}
}
