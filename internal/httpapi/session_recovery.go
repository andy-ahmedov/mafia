package httpapi

import (
	"context"
	"net/http"
	"time"
)

// recoverSessionHandler is an explicit transfer, never an automatic login retry.
// A surviving browser cookie or the original launch URL proves local access.
func (s *Server) recoverSessionHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := decode(r, &req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	s.ownerMu.Lock()
	defer s.ownerMu.Unlock()
	s.mu.Lock()
	cookie, err := r.Cookie("mafia_session")
	allowed := s.session != "" && ((err == nil && cookie.Value == s.session) || (req.Token != "" && req.Token == s.bootstrap))
	s.mu.Unlock()
	if !allowed {
		http.Error(w, "для передачи управления нужна сессия браузера или исходная ссылка запуска", 403)
		return
	}
	key, err := token()
	if err != nil {
		http.Error(w, "session unavailable", 500)
		return
	}
	tab, err := token()
	if err != nil {
		http.Error(w, "session unavailable", 500)
		return
	}
	if s.lab != nil {
		// Once accepted, closing the requesting tab cannot cancel the pause.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer cancel()
		if err := s.lab.releaseScreen(ctx); err != nil {
			http.Error(w, "не удалось сохранить паузу; управление не передано", 500)
			return
		}
	}
	s.mu.Lock()
	s.session, s.tabToken = key, tab
	if s.ownerChanged != nil {
		close(s.ownerChanged)
	}
	s.ownerChanged = make(chan struct{})
	// Revoked stream cleanup must not disconnect its replacement.
	s.streamID++
	s.streamActive = false
	s.mu.Unlock()
	// Waiting for an accepted command or its pause must not consume the
	// response deadline that delivers the replacement credentials.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
	http.SetCookie(w, &http.Cookie{Name: "mafia_session", Value: key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 12 * 60 * 60})
	jsonOut(w, 200, map[string]any{"ok": true, "tabToken": tab})
}
