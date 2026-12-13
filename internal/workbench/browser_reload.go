package workbench

import (
	"context"
	"net/http"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// A restart restores the browser's tabs (guest-start.sh,
// --restore-last-session) before the workbench opens the network, so each
// lands on Chromium's error page (ErrGateClosed at the gate). Every grant,
// the gate going from closed to open, asks the browser to reload the tabs
// that sit on an error page. Until that ends the status says
// browser_reloading and the browser page keeps its veil.
const browserTabReloadTimeout = 10 * time.Second

func (s *Server) beginBrowserTabReload() {
	s.mu.Lock()
	s.browserReloads++
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			s.browserReloads--
			s.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(s.lifetimeContext(), browserTabReloadTimeout)
		defer cancel()
		reload := s.browserTabReload
		if reload == nil {
			reload = s.reloadUnreachableTabs
		}
		if err := reload(ctx); err != nil && ctx.Err() == nil {
			_ = diagnostics.New(s.profile).Record("warn", "browser-reload", "网络放行后未能刷新停在错误页的标签："+err.Error())
		}
	}()
}

func (s *Server) reloadUnreachableTabs(ctx context.Context) error {
	s.mu.Lock()
	ready, token := s.ready, s.credentials.Token
	s.mu.Unlock()
	if !ready {
		return nil
	}
	_, err := s.guestAPI(ctx, token, http.MethodPost, "/reload-unreachable", []byte("{}"))
	return err
}
