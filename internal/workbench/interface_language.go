package workbench

import (
	"net/http"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/uilocale"
)

// interfaceLanguageProfile is the directory whose preference names the
// interface language.
func (s *Server) interfaceLanguageProfile() string {
	if s.appUpdateConfigPath != "" {
		return filepath.Dir(s.appUpdateConfigPath)
	}
	return s.profile
}

// activeInterfaceLanguage is the interface language in use: the saved one,
// or the host's when it follows the system.
func (s *Server) activeInterfaceLanguage() string {
	return uilocale.Load(s.interfaceLanguageProfile()).Active(uilocale.Host())
}

func (s *Server) interfaceLanguage(w http.ResponseWriter, r *http.Request) {
	profile := s.interfaceLanguageProfile()
	path := filepath.Join(profile, uilocale.PreferenceFile)
	var pref uilocale.Preference
	if r.Method == http.MethodPost {
		if !readJSON(w, r, &pref, 1024) {
			return
		}
		if !uilocale.Valid(pref.Language) {
			http.Error(w, "请选择支持的界面语言。", http.StatusBadRequest)
			return
		}
		if err := writePrivate(path, pref); err != nil {
			http.Error(w, "无法保存界面语言，请重试。", http.StatusInternalServerError)
			return
		}
	} else {
		pref = uilocale.Load(profile)
	}
	system := uilocale.Host()
	jsonReply(w, struct {
		uilocale.Preference
		Active string `json:"active"`
		System string `json:"system"`
	}{pref, pref.Active(system), system})
}
