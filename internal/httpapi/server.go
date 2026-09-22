package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/input/simulated"
	"github.com/andy-ahmedov/mafia/internal/storage"
	"github.com/andy-ahmedov/mafia/web"
)

type Server struct {
	mu sync.Mutex
	// Ownership changes wait for authenticated requests and stream writes.
	// Authentication and its effect must belong to the same owner.
	ownerMu        sync.RWMutex
	commandsMu     sync.Mutex
	store          *storage.Store
	registry       *input.Registry
	simulator      *simulated.Source
	lab            *lab
	inputMode      string
	config         config.GameConfig
	configRevision uint64
	bootstrap      string
	session        string
	tabToken       string
	streamActive   bool
	streamID       uint64
	ownerChanged   chan struct{}
	shutdownEvents chan struct{}
	closeOnce      sync.Once
	host           string
	shutdown       func()
	listener       net.Listener
	http           *http.Server
	receipts       map[string]json.RawMessage
}

func token() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func New(ctx context.Context, store *storage.Store, registry *input.Registry, sim *simulated.Source, mode string, shutdown func()) (*Server, error) {
	c, err := store.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	boot, err := token()
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Server{store: store, registry: registry, simulator: sim, inputMode: mode, config: c, bootstrap: boot, host: l.Addr().String(), shutdown: shutdown, listener: l, receipts: map[string]json.RawMessage{}, shutdownEvents: make(chan struct{}), ownerChanged: make(chan struct{})}
	if sim != nil {
		s.lab, err = newLab(ctx, store, registry)
		if err != nil {
			l.Close()
			return nil, err
		}
	}
	s.http = &http.Server{Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	return s, nil
}
func (s *Server) BrowserURL() string { return "http://" + s.host + "/#" + s.bootstrap }
func (s *Server) BaseURL() string    { return "http://" + s.host + "/" }
func (s *Server) Serve() error {
	err := s.http.Serve(s.listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
func (s *Server) Close(ctx context.Context) error {
	s.closeOnce.Do(func() { close(s.shutdownEvents) })
	if s.lab != nil {
		s.lab.close()
	}
	return s.http.Shutdown(ctx)
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.index)
	mux.HandleFunc("GET /ui/app.js", s.asset)
	mux.HandleFunc("GET /ui/style.css", s.asset)
	mux.HandleFunc("GET /ui/setup.css", s.asset)
	mux.HandleFunc("GET /ui/rules.css", s.asset)
	mux.HandleFunc("GET /ui/audio.mjs", s.asset)
	mux.HandleFunc("GET /ui/game-ui.mjs", s.asset)
	mux.HandleFunc("GET /ui/roles.mjs", s.asset)
	mux.HandleFunc("GET /ui/timer-editor.mjs", s.asset)
	mux.HandleFunc("GET /ui/assets/{name}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("name") {
		case "roles.png", "pt-serif.ttf", "pt-sans.ttf", "pt-sans-bold.ttf", "setup-scene.webp", "setup-icons.svg":
			s.asset(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("GET /ui/assets/rules-icons/{name}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("name") {
		case "book.svg", "save.svg", "folder.svg", "file.svg", "upload.svg", "reset.svg", "shield.svg", "settings.svg", "players.svg", "microphone.svg", "clock.svg", "roles.svg", "list.svg":
			s.asset(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("GET /ui/audio/{name}", s.audioAsset)
	mux.HandleFunc("POST /api/session", s.sessionHandler)
	mux.HandleFunc("POST /api/session/recover", s.recoverSessionHandler)
	mux.HandleFunc("GET /api/view", s.viewHandler)
	mux.HandleFunc("GET /api/events", s.eventsHandler)
	mux.HandleFunc("POST /api/commands", s.commandsHandler)
	mux.HandleFunc("POST /api/heartbeat", s.heartbeatHandler)
	mux.HandleFunc("POST /api/shutdown", s.shutdownHandler)
	mux.HandleFunc("GET /healthz", s.healthHandler)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != s.host {
			http.Error(w, "invalid Host", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		if r.Method == http.MethodPost && r.Header.Get("Origin") != "http://"+s.host {
			http.Error(w, "invalid Origin", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
func (s *Server) index(w http.ResponseWriter, r *http.Request) { s.serveAsset(w, "ui/index.html") }
func (s *Server) asset(w http.ResponseWriter, r *http.Request) {
	s.serveAsset(w, strings.TrimPrefix(r.URL.Path, "/"))
}
func (s *Server) audioAsset(w http.ResponseWriter, r *http.Request) {
	if s.lab == nil {
		http.NotFound(w, r)
		return
	}
	name := r.PathValue("name")
	if !strings.HasSuffix(name, ".wav") {
		http.NotFound(w, r)
		return
	}
	clip, err := s.lab.voice.Standalone(strings.TrimSuffix(name, ".wav"))
	if err != nil || !strings.HasSuffix(clip.URL, "/"+name) {
		http.NotFound(w, r)
		return
	}
	data, err := web.Assets.ReadFile(strings.TrimPrefix(clip.URL, "/"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}
func (s *Server) serveAsset(w http.ResponseWriter, path string) {
	data, err := web.Assets.ReadFile(path)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if strings.HasSuffix(path, ".html") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	} else if strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".mjs") {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	} else if strings.HasSuffix(path, ".css") {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	} else if strings.HasSuffix(path, ".svg") {
		w.Header().Set("Content-Type", "image/svg+xml")
	}
	w.Write(data)
}
func jsonOut(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func decode(r *http.Request, dst any) error {
	data, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil {
		return err
	}
	if len(data) > 1<<20 {
		return errors.New("запрос слишком большой")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := d.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("лишние данные после JSON")
	}
	return nil
}
func (s *Server) sessionHandler(w http.ResponseWriter, r *http.Request) {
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
	defer s.mu.Unlock()
	if req.Token != s.bootstrap {
		http.Error(w, "invalid bootstrap token", 403)
		return
	}
	if s.session != "" {
		if cookie, err := r.Cookie("mafia_session"); err == nil && cookie.Value == s.session {
			http.Error(w, "управляющая вкладка уже открыта", 409)
			return
		}
		http.Error(w, "уже открыта управляющая вкладка", 409)
		return
	}
	key, err := token()
	if err != nil {
		http.Error(w, "session unavailable", 500)
		return
	}
	s.session = key
	s.tabToken, err = token()
	if err != nil {
		s.session = ""
		http.Error(w, "session unavailable", 500)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "mafia_session", Value: key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 12 * 60 * 60})
	jsonOut(w, 200, map[string]any{"ok": true, "tabToken": s.tabToken})
}
func (s *Server) authorized(r *http.Request) bool {
	cookie, err := r.Cookie("mafia_session")
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session != "" && cookie.Value == s.session && r.Header.Get("X-Mafia-Tab") == s.tabToken
}
func (s *Server) requireSession(w http.ResponseWriter, r *http.Request) bool {
	if !s.authorized(r) {
		http.Error(w, "no active session", 401)
		return false
	}
	return true
}

type view struct {
	Mode           string                       `json:"mode"`
	Config         config.GameConfig            `json:"config"`
	Fields         []config.Field               `json:"fields"`
	Presets        map[string]config.GameConfig `json:"presets"`
	Diagnostics    input.Snapshot               `json:"diagnostics"`
	ConfigRevision uint64                       `json:"configRevision"`
	Stage          string                       `json:"stage"`
	Lab            *labView                     `json:"lab,omitempty"`
}

func (s *Server) view(ctx context.Context) (view, error) {
	s.mu.Lock()
	c := s.config
	rev := s.configRevision
	s.mu.Unlock()
	presets := config.Presets()
	saved, err := s.store.ListPresets(ctx)
	if err != nil {
		return view{}, err
	}
	for name, c := range saved {
		presets[name] = c
	}
	v := view{Mode: s.inputMode, Config: c, Fields: config.Fields(), Presets: presets, Diagnostics: s.registry.Snapshot(), ConfigRevision: rev, Stage: "Настройка и диагностика. Игровой интерфейс пока не подключён."}
	if s.lab != nil {
		v.Lab = s.lab.project()
		v.Stage = "Симулированный игровой стенд с записанным голосом. Настоящие пульты не задействованы."
	}
	return v, nil
}
func (s *Server) viewHandler(w http.ResponseWriter, r *http.Request) {
	s.ownerMu.RLock()
	defer s.ownerMu.RUnlock()
	if !s.requireSession(w, r) {
		return
	}
	v, err := s.view(r.Context())
	if err != nil {
		http.Error(w, "ошибка чтения настроек", 500)
		return
	}
	jsonOut(w, 200, v)
}
func (s *Server) eventsHandler(w http.ResponseWriter, r *http.Request) {
	s.ownerMu.RLock()
	if !s.requireSession(w, r) {
		s.ownerMu.RUnlock()
		return
	}
	s.mu.Lock()
	if s.streamActive {
		s.mu.Unlock()
		s.ownerMu.RUnlock()
		http.Error(w, "управляющий поток уже открыт", 409)
		return
	}
	s.streamActive = true
	s.streamID++
	streamID := s.streamID
	ownerChanged := s.ownerChanged
	s.mu.Unlock()
	if s.lab != nil {
		_ = s.lab.screenConnection(r.Context(), streamID, true)
	}
	s.ownerMu.RUnlock()
	defer func() {
		s.ownerMu.RLock()
		defer s.ownerMu.RUnlock()
		s.mu.Lock()
		current := s.streamID == streamID
		s.mu.Unlock()
		if !current {
			return
		}
		// Persist the pause before admitting a replacement stream. The old
		// request is already cancelled, but its safety action still belongs to Go.
		if s.lab != nil {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
			defer cancel()
			_ = s.lab.screenConnection(ctx, streamID, false)
		}
		s.mu.Lock()
		s.streamActive = false
		s.mu.Unlock()
	}()
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "SSE unavailable", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Mafia-Stream", strconv.FormatUint(streamID, 10))
	w.Header().Set("X-Accel-Buffering", "no")
	refresh := time.NewTicker(250 * time.Millisecond)
	defer refresh.Stop()
	lastConfig := uint64(^uint64(0))
	lastInput := uint64(^uint64(0))
	lastLab := "initial"
	lastHeartbeat := time.Now()
	for {
		// A completed transfer cannot be followed by a private write from the
		// revoked stream, including a view assembled before the transfer.
		s.ownerMu.RLock()
		if !s.authorized(r) {
			s.ownerMu.RUnlock()
			return
		}
		// Bound slow clients so they cannot prevent an explicit transfer.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
		s.mu.Lock()
		configRev := s.configRevision
		s.mu.Unlock()
		inputRev := s.registry.Snapshot().Revision
		labStamp := ""
		if s.lab != nil {
			labStamp = s.lab.stamp()
		}
		if configRev != lastConfig || inputRev != lastInput || labStamp != lastLab {
			v, err := s.view(r.Context())
			if err != nil {
				s.ownerMu.RUnlock()
				return
			}
			data, _ := json.Marshal(v)
			if _, err = fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				s.ownerMu.RUnlock()
				return
			}
			f.Flush()
			lastConfig = configRev
			lastInput = inputRev
			lastLab = labStamp
			lastHeartbeat = time.Now()
		} else if time.Since(lastHeartbeat) >= time.Second {
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				s.ownerMu.RUnlock()
				return
			}
			f.Flush()
			lastHeartbeat = time.Now()
		}
		s.ownerMu.RUnlock()
		select {
		case <-ownerChanged:
			return
		case <-s.shutdownEvents:
			return
		case <-r.Context().Done():
			return
		case <-refresh.C:
		}
	}
}

type command struct {
	GameID           string          `json:"gameId,omitempty"`
	Context          string          `json:"context,omitempty"`
	Action           string          `json:"action,omitempty"`
	Target           int             `json:"target,omitempty"`
	Type             string          `json:"type"`
	CommandID        string          `json:"commandId"`
	Config           json.RawMessage `json:"config,omitempty"`
	Name             string          `json:"name,omitempty"`
	ConnectionID     string          `json:"connectionId,omitempty"`
	Mode             string          `json:"mode,omitempty"`
	Count            int             `json:"count,omitempty"`
	Index            int             `json:"index,omitempty"`
	Channel          string          `json:"channel,omitempty"`
	Down             bool            `json:"down,omitempty"`
	WindowID         uint64          `json:"windowId,omitempty"`
	CueID            string          `json:"cueId,omitempty"`
	Timers           *config.Timers  `json:"timers,omitempty"`
	ExpectedRevision uint64          `json:"expectedRevision,omitempty"`
}

func (s *Server) commandsHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireSession(w, r) {
		return
	}
	var req command
	if err := decode(r, &req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if len(req.CommandID) < 8 || len(req.CommandID) > 100 {
		http.Error(w, "invalid commandId", 400)
		return
	}
	// Reading a stalled request body must not block transfer. Recheck its
	// owner after decoding, then serialize authentication with the effect.
	s.ownerMu.RLock()
	defer s.ownerMu.RUnlock()
	if !s.requireSession(w, r) {
		return
	}
	// Once authenticated and decoded, a command belongs to the server. A tab
	// reload must not cancel its SQLite transaction or turn into SAFETY_STOP.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	s.commandsMu.Lock()
	defer s.commandsMu.Unlock()
	s.mu.Lock()
	if prior, ok := s.receipts[req.CommandID]; ok {
		s.mu.Unlock()
		jsonOut(w, 200, prior)
		return
	}
	s.mu.Unlock()
	// Settings receipts survive cache eviction and process restarts. Check them
	// before current validation, preset lookup or the active-game settings lock.
	if req.Type == "saveConfig" || req.Type == "loadPreset" || req.Type == "savePreset" {
		found, err := s.store.SettingsCommandApplied(ctx, req.CommandID)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if found {
			jsonOut(w, 200, json.RawMessage(`{"ok":true}`))
			return
		}
	}
	var err error
	var applied bool
	if s.lab != nil && s.lab.state().GameID != "" && s.lab.state().Phase != "GAME_OVER" && (req.Type == "saveConfig" || req.Type == "loadPreset" || req.Type == "startCalibration") {
		http.Error(w, "настройки и калибровка активной тестовой партии не меняются", 400)
		return
	}
	switch req.Type {
	case "saveConfig":
		var c config.GameConfig
		c, err = config.Decode(req.Config)
		if err == nil {
			applied, err = s.store.SaveConfigCommand(ctx, req.CommandID, c)
		}
		if err == nil && applied {
			s.mu.Lock()
			s.config = c
			s.configRevision++
			s.mu.Unlock()
		}
	case "savePreset":
		s.mu.Lock()
		c := s.config
		s.mu.Unlock()
		applied, err = s.store.SavePresetCommand(ctx, req.CommandID, req.Name, c)
		if err == nil && applied {
			s.mu.Lock()
			s.configRevision++
			s.mu.Unlock()
		}
	case "loadPreset":
		v, loadErr := s.view(ctx)
		if loadErr != nil {
			err = loadErr
			break
		}
		c, ok := v.Presets[req.Name]
		if !ok {
			err = errors.New("пресет не найден")
			break
		}
		applied, err = s.store.SaveConfigCommand(ctx, req.CommandID, c)
		if err == nil && applied {
			s.mu.Lock()
			s.config = c
			s.configRevision++
			s.mu.Unlock()
		}
	case "startCalibration":
		err = s.registry.StartCalibration(req.ConnectionID, req.Mode, req.Count)
	case "cancelCalibration":
		s.registry.CancelCalibration()
	case "simulate":
		if s.simulator == nil {
			err = errors.New("симуляция выключена")
		} else {
			err = s.simulator.Set(req.Index, req.Channel, req.Down)
		}
	case "startTestGame":
		if s.lab == nil {
			err = errors.New("тестовый стенд доступен только в --input=simulated")
		} else {
			s.mu.Lock()
			c := s.config
			s.mu.Unlock()
			err = s.lab.start(ctx, c, req.CommandID)
		}
	case "testInput":
		if s.lab == nil {
			err = errors.New("тестовый стенд выключен")
		} else {
			err = s.lab.semanticInput(ctx, req)
		}
	case "testCue":
		if s.lab == nil {
			err = errors.New("тестовый стенд выключен")
		} else {
			err = s.lab.finishCue(ctx, req.CommandID, req.WindowID, req.CueID)
		}
	case "testName", "testSkip", "testPause", "testResume", "testAbort", "testAdjustTimers":
		if s.lab == nil {
			err = errors.New("тестовый стенд выключен")
		} else if _, found, receiptErr := s.store.Receipt(ctx, req.GameID, req.CommandID); receiptErr != nil {
			err = receiptErr
		} else if found {
			// A lost acknowledgement still succeeds after another game starts,
			// even if its in-memory HTTP receipt has already been evicted.
		} else {
			kind := map[string]string{"testName": "name", "testSkip": "skip", "testPause": "pause", "testResume": "resume", "testAbort": "abort", "testAdjustTimers": "adjust_timers"}[req.Type]
			err = s.lab.command(ctx, req, kind)
		}
	default:
		err = errors.New("неизвестная команда")
	}
	if err != nil {
		var issues config.Issues
		if errors.As(err, &issues) {
			jsonOut(w, http.StatusUnprocessableEntity, map[string]any{"error": "конфигурация недопустима", "issues": issues})
			return
		}
		http.Error(w, err.Error(), 400)
		return
	}
	result := json.RawMessage(`{"ok":true}`)
	s.mu.Lock()
	if len(s.receipts) > 1000 {
		s.receipts = map[string]json.RawMessage{}
	}
	s.receipts[req.CommandID] = result
	s.mu.Unlock()
	jsonOut(w, 200, result)
}
func (s *Server) heartbeatHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireSession(w, r) {
		return
	}
	var req struct {
		StreamID    uint64 `json:"streamId"`
		ScreenReady bool   `json:"screenReady"`
	}
	if err := decode(r, &req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	s.ownerMu.RLock()
	defer s.ownerMu.RUnlock()
	if !s.requireSession(w, r) {
		return
	}
	if s.lab != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer cancel()
		if err := s.lab.heartbeat(ctx, req.StreamID, req.ScreenReady); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
	}
	jsonOut(w, 200, map[string]bool{"ok": true})
}
func (s *Server) shutdownHandler(w http.ResponseWriter, r *http.Request) {
	s.ownerMu.RLock()
	defer s.ownerMu.RUnlock()
	if !s.requireSession(w, r) {
		return
	}
	jsonOut(w, 200, map[string]bool{"ok": true})
	go s.shutdown()
}
func (s *Server) healthHandler(w http.ResponseWriter, r *http.Request) {
	d := s.registry.Snapshot()
	jsonOut(w, 200, map[string]any{"status": "setup", "inputMode": s.inputMode, "inputFault": d.Fault})
}
