package appupdate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostproxy"
)

// Application maintenance goes through the environment's 前置 first when its
// route has one (in China the update source is reached the
// way Ferry is), then host proxy settings, and opens the whole route only
// after both failed to connect. HTTP errors retain their original meaning,
// including release absence and update-source rate limits, except those that
// may only mean the 前置 (refusedRelay). A route whose archive transfer
// stalls gives way to the next one, which continues from the stored bytes;
// after the last one the first has its turn again.
func updateClient(configPath string) *http.Client {
	return updateHTTPClient(routeTransport(configPath))
}

func routeTransport(configPath string) *updateTransport {
	return &updateTransport{
		host: hostproxy.NewTransport(), hostTimeout: 12 * time.Second,
		openRelay:   func(ctx context.Context) (*http.Client, error) { return relayClient(ctx, configPath) },
		openManaged: func(ctx context.Context) (*http.Client, error) { return managedClient(ctx, configPath) },
	}
}

// PluginMarketClient reads the community plugin market the way application
// maintenance goes: the environment's 前置, then this computer's network,
// then the whole route. Redirects follow the default policy; the market
// checks every archive against the digest its list gives.
func PluginMarketClient(configPath string) *http.Client {
	transport := routeTransport(configPath)
	transport.market = true
	return &http.Client{Transport: transport, Timeout: 2 * time.Minute}
}

func updateHTTPClient(transport http.RoundTripper) *http.Client {
	// No overall deadline: metadata requests carry a context deadline and the
	// archive transfer is bounded by its stall watchdog instead.
	return &http.Client{Transport: transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !allowedURL(r.URL, true) {
			return errors.New("更新下载重定向被拒绝")
		}
		return nil
	}}
}

type updateTransport struct {
	host        http.RoundTripper
	hostTimeout time.Duration
	// openRelay is the route's 前置 alone; errNoRelay when it has none.
	openRelay   func(context.Context) (*http.Client, error)
	relayOnce   sync.Once
	relay       *http.Client
	relayFailed atomic.Bool
	// These routes answered, and then an archive transfer over them stalled.
	relayStalled, hostStalled atomic.Bool

	openManaged func(context.Context) (*http.Client, error)
	// market says the requests read the plugin market, not the update source.
	market     bool
	once       sync.Once
	managed    *http.Client
	managedErr error
}

// errNoRelay: the environment's route has no 前置 (one node, or no proxy
// applied); the update goes over this computer's network as before.
var errNoRelay = errors.New("no relay hop")

func (t *updateTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	if t.openRelay != nil && !t.relayFailed.Load() && !t.relayStalled.Load() {
		t.relayOnce.Do(func() {
			if t.relay, _ = t.openRelay(req.Context()); t.relay == nil {
				t.relayFailed.Store(true)
			}
		})
		if !t.relayFailed.Load() {
			resp, err := t.bounded(req, t.relay.Transport, func() { t.relayStalled.Store(true) })
			if err == nil && !refusedRelay(resp.StatusCode) {
				return resp, nil
			}
			if err == nil {
				resp.Body.Close()
			}
			if err := req.Context().Err(); err != nil {
				return nil, err
			}
			// Later requests of this operation go straight to the next route.
			t.relayFailed.Store(true)
		}
	}
	if !t.hostStalled.Load() {
		if resp, err := t.bounded(req, t.host, func() { t.hostStalled.Store(true) }); err == nil {
			return resp, nil
		}
	}
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	t.once.Do(func() { t.managed, t.managedErr = t.openManaged(req.Context()) })
	if t.managedErr != nil {
		if t.startOver() {
			return t.RoundTrip(req)
		}
		return nil, &networkUnavailableError{cause: t.managedErr, market: t.market}
	}
	resp, err := t.managed.Transport.RoundTrip(req)
	if err != nil {
		t.startOver()
		return nil, err
	}
	resp.Body = &routeBody{ReadCloser: resp.Body, cancel: func() {}, stalled: func() { t.startOver() }}
	return resp, nil
}

// startOver gives the routes left because of a stall another turn, and
// reports whether there was one.
func (t *updateTransport) startOver() bool {
	relay, host := t.relayStalled.Swap(false), t.hostStalled.Swap(false)
	return relay || host
}

// refusedRelay says the answer may only be about the 前置's address, which
// many people share and the update source can limit or refuse: this
// computer's own network asks again. A 404 is about the release.
func refusedRelay(status int) bool {
	return status == http.StatusForbidden || status == http.StatusTooManyRequests || status >= 500
}

// bounded sends req on route, bounding connection and response-header time
// without limiting a healthy archive transfer. Cancelling the caller must
// never start a second route. stalled marks the route when the transfer over
// it then stops (download).
func (t *updateTransport) bounded(req *http.Request, route http.RoundTripper, stalled func()) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	timer := time.AfterFunc(t.hostTimeout, cancel)
	resp, err := route.RoundTrip(req.Clone(ctx))
	stopped := timer.Stop()
	if err == nil && stopped && ctx.Err() == nil {
		resp.Body = &routeBody{ReadCloser: resp.Body, cancel: cancel, stalled: stalled}
		return resp, nil
	}
	cancel()
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err == nil {
		err = context.DeadlineExceeded
	}
	return nil, err
}

func (t *updateTransport) CloseIdleConnections() {
	if closer, ok := t.host.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
	if t.relay != nil {
		t.relay.CloseIdleConnections()
	}
	if t.managed != nil {
		t.managed.CloseIdleConnections()
	}
}

type routeBody struct {
	io.ReadCloser
	cancel  context.CancelFunc
	stalled func()
}

type networkUnavailableError struct {
	cause  error
	market bool
}

func (e *networkUnavailableError) Error() string {
	if e.market {
		return "主机网络无法连接插件市场，代理也不可用：" + e.cause.Error()
	}
	return "主机网络无法连接更新源，代理也不可用：" + e.cause.Error()
}
func (e *networkUnavailableError) Unwrap() error { return e.cause }

func (b *routeBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}
