package mcpserver

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"
	"time"
)

// The server's lifecycle (design 5.5 to 5.8): the root context that every
// handler's context derives from, the slots that bound how many calls run
// at once, what a call holds until its work stops, each call's budget, and
// the one place that starts a goroutine.

// safeGo runs f in a goroutine of its own, the only way the server starts
// one, and sends what it returns, or the panic it recovered as an error,
// on the channel it returns, which has room for it. name says what f is,
// for the error.
func safeGo(ctx context.Context, name string, f func(ctx context.Context) error) <-chan error {
	done := make(chan error, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- fmt.Errorf("%s panicked: %v\n%s", name, p, debug.Stack())
			}
		}()
		done <- f(ctx)
	}()
	return done
}

// rootContext returns ctx, a request's context, cut also by the root
// context, so that shutting down ends every running handler at once: the
// SDK cancels a request's context when the client cancels it or its input
// ends, but not on a signal.
func (s *Server) rootContext(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.root, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// begin marks a call as running until the function it returns is called,
// once the call and the works that it left running have ended (hold), so
// that Close can wait for them.
func (s *Server) begin() func() {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls--
		if s.calls == 0 && s.drained != nil {
			close(s.drained)
			s.drained = nil
		}
	}
}

// A hold is what a call keeps until it has ended and every work that it
// left running has stopped (keep): its place among the running calls that
// Close waits for, and its slot. A call of get_value_history answers by
// its deadline though its work, stuck in a step that does not check the
// call's context, runs on to its next check; until then the work keeps
// what the call held, so that no more calls and works run at once than the
// slots allow, and Close waits for the work as for a running call.
type hold struct {
	mu sync.Mutex
	// n counts the call, until it ends, and each work that it left running.
	n int
	// ends give back what the call holds, in the order it took them.
	ends []func()
}

// newHold returns the hold of a call that has taken what end gives back.
func newHold(end func()) *hold { return &hold{n: 1, ends: []func(){end}} }

// add adds end, which gives back something more that the call has taken.
func (h *hold) add(end func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ends = append(h.ends, end)
}

// keep keeps what h holds for a work that the call starts, until the
// function it returns is called, once the work has stopped.
func (h *hold) keep() func() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.n++
	return sync.OnceFunc(h.drop)
}

// drop ends what the call, or one of its works, keeps; the last gives back
// what h holds, in the order the call took it.
func (h *hold) drop() {
	h.mu.Lock()
	h.n--
	var ends []func()
	if h.n == 0 {
		ends, h.ends = h.ends, nil
	}
	h.mu.Unlock()
	for _, end := range ends {
		end()
	}
}

// takeSlot waits for one of the call slots, at most the slot wait or until
// ctx ends, and returns the function that gives it back. It fails with
// busy when every slot stayed taken.
func (s *Server) takeSlot(ctx context.Context) (func(), error) {
	release := func() { <-s.slots }
	select {
	case s.slots <- struct{}{}:
		return release, nil
	default:
	}
	wait := time.NewTimer(s.o.SlotWait)
	defer wait.Stop()
	select {
	case s.slots <- struct{}{}:
		return release, nil
	case <-wait.C:
	case <-ctx.Done():
	}
	return nil, &toolErr{code: codeBusy, msg: s.mask.compose("%d calls are already running; try again in a moment.", s.o.MaxCalls)}
}

// reserve is how much of a call's budget a walk keeps back: it begins no
// further request with less than this left, and answers with what it has.
func (c *call) reserve() time.Duration {
	return min(10*time.Second, c.budget/4)
}

// roomForMore reports whether the call has time left for another request
// beyond its reserve.
func (c *call) roomForMore() bool {
	return time.Until(c.deadline) > c.reserve()
}

// closeWait is how long Close waits for running calls, and then for the
// store's reader to close.
const closeWait = 200 * time.Millisecond

// Close ends the root context, so that every running handler ends, waits
// at most 200 ms for them, and for the works that their calls left running
// (hold), and closes the store's reader, waiting at most 200 ms for that,
// and logging what went wrong. A call that comes afterwards finds its
// context ended.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.cancelRoot()
		s.mu.Lock()
		var drained chan struct{}
		if s.calls > 0 {
			drained = make(chan struct{})
			s.drained = drained
		}
		s.mu.Unlock()
		if drained != nil {
			select {
			case <-drained:
			case <-time.After(closeWait):
			}
		}
		closed := safeGo(context.Background(), "closing the store", func(context.Context) error { return s.store.close() })
		select {
		case s.closeErr = <-closed:
			if s.closeErr != nil {
				s.log.Warn("the store's reader did not close cleanly", "component", "store", "error", s.closeErr)
			}
		case <-time.After(closeWait):
			s.log.Warn("the store's reader took more than 200 ms to close; the server stops without waiting")
		}
	})
	return s.closeErr
}
