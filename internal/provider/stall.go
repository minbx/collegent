package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// ErrStalled: the model's connection stayed open but sent nothing for
// StallTimeout. Gateways sometimes leave a stream hanging like that; without
// this the agent would wait until the whole run timed out, holding one of
// the endpoint's concurrency slots.
var ErrStalled = errors.New("the model sent nothing for too long")

// StallTimeout is how long a model call may go without receiving a single
// byte (waiting for the response, or between parts of the stream). Reasoning
// models that think silently still send keep-alives or reasoning deltas, so a
// gap this long means the stream is stuck.
var StallTimeout = 4 * time.Minute

// httpClient is shared by the providers: no overall timeout (long answers
// stream for minutes), but a stalled connection is cut.
var httpClient = &http.Client{Transport: stallTransport{base: http.DefaultTransport}}

type stallTransport struct{ base http.RoundTripper }

func (t stallTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	w := &stallWatch{cancel: cancel, limit: StallTimeout}
	w.timer = time.AfterFunc(w.limit, w.fire)
	resp, err := t.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		w.close()
		if w.fired.Load() {
			return nil, w.err()
		}
		return nil, err
	}
	w.timer.Reset(w.limit)
	resp.Body = &stallBody{rc: resp.Body, w: w}
	return resp, nil
}

type stallWatch struct {
	cancel context.CancelFunc
	limit  time.Duration
	timer  *time.Timer
	fired  atomic.Bool
	once   sync.Once
}

func (w *stallWatch) fire() {
	w.fired.Store(true)
	w.cancel()
}

func (w *stallWatch) err() error {
	return fmt.Errorf("%w (%s without data)", ErrStalled, w.limit.Round(time.Second))
}

func (w *stallWatch) close() {
	w.once.Do(func() {
		w.timer.Stop()
		w.cancel()
	})
}

type stallBody struct {
	rc io.ReadCloser
	w  *stallWatch
}

func (b *stallBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 && !b.w.fired.Load() {
		b.w.timer.Reset(b.w.limit)
	}
	if err != nil && err != io.EOF && b.w.fired.Load() {
		return n, b.w.err()
	}
	return n, err
}

func (b *stallBody) Close() error {
	b.w.close()
	return b.rc.Close()
}
