package workbench

import (
	"errors"
	"net/http"

	"github.com/Lee-xeo/Claude-Cage/internal/proxyimport"
)

var discoverProxyConfigs = proxyimport.Discover

func (s *Server) proxyLocalConfigs(w http.ResponseWriter, r *http.Request) {
	if !s.requireLocalConfigAccess(w, r) {
		return
	}
	configs, err := discoverProxyConfigs([]byte(s.token))
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"configs": configs})
}

func (s *Server) requireLocalConfigAccess(w http.ResponseWriter, r *http.Request) bool {
	if !s.hasTrustedView(r) {
		http.Error(w, "请在这台电脑的 Cage lite 窗口中导入本机代理配置；其他连接可手动上传配置文件", http.StatusForbidden)
		return false
	}
	return true
}

// localProxyConfig reads the configuration again. As the 前置 of the Ferry
// steps it becomes a source of its own (Config.RelaySource): the user's own
// import of it stays theirs, and a new list never meets a route that uses the
// old one. It is updated daily from its link, unless the nodes come from
// providers, which that link's answer lacks.
func (s *Server) localProxyConfig(id string, relay bool) (proxyInput, error) {
	configs, err := discoverProxyConfigs([]byte(s.token))
	if err != nil {
		return proxyInput{}, err
	}
	for _, config := range configs {
		if config.ID != id {
			continue
		}
		if config.Error != "" {
			return proxyInput{}, errors.New(config.Error)
		}
		in := proxyInput{ID: config.SourceID, Name: config.Client + " · " + config.Name, URL: config.URL, Content: string(config.Data)}
		if relay {
			in.ID = config.RelaySource
			if config.URL != "" && !config.Providers {
				in.Interval = 24
			}
		}
		return in, nil
	}
	return proxyInput{}, errors.New("这份配置已经更新或不在原位置，请点击“重新检测”后再导入")
}
