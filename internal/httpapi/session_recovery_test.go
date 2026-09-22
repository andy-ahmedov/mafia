package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func (f *labHTTPFixture) recoverSession(body any) {
	f.t.Helper()
	resp := f.request("POST", "/api/session/recover", body)
	if resp.Code != http.StatusOK {
		f.t.Fatalf("recover session: %d %s", resp.Code, resp.Body)
	}
	var result struct {
		TabToken string `json:"tabToken"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil || result.TabToken == "" {
		f.t.Fatalf("missing replacement tab token: %v", err)
	}
	f.cookie, f.tab = resp.Result().Cookies()[0], result.TabToken
}

func TestSessionRecoveryPausesAndRevokesPreviousOwner(t *testing.T) {
	f := newLabHTTPFixture(t)
	stream, streamID := f.openStream()
	if stream.StatusCode != 200 {
		t.Fatal(stream.StatusCode)
	}
	f.accepted(command{Type: "startTestGame", CommandID: "recovery-create"})
	f.accepted(addressedControl(f.s.lab, "recovery-name", "testName", "Сохранённое имя"))
	oldCookie, oldTab := f.cookie, f.tab
	oldCommand := addressedControl(f.s.lab, "recovery-old-pause", "testPause", "")
	f.tab = "" // Same browser cookie, but sessionStorage was lost.
	if resp := f.request("GET", "/api/view", nil); resp.Code != 401 {
		t.Fatalf("lost tab token status %d", resp.Code)
	}
	f.recoverSession(map[string]string{})
	if f.cookie.Value == oldCookie.Value || f.tab == oldTab {
		t.Fatal("transfer reused old credentials")
	}
	state := f.s.lab.state()
	saved, found, err := f.s.store.ActiveGame(context.Background())
	if err != nil || !found || state.Execution != "PAUSED" || saved.Execution != "PAUSED" || saved.Revision != state.Revision || state.DealCardVisible || state.Players[0].Name != "Сохранённое имя" {
		t.Fatalf("unsafe transfer: state=%+v saved=%+v err=%v", state, saved, err)
	}
	ended := make(chan error, 1)
	go func() { _, err := io.Copy(io.Discard, stream.Body); ended <- err }()
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("revoked stream stayed open")
	}
	newCookie, newTab := f.cookie, f.tab
	for _, cookie := range []*http.Cookie{oldCookie, newCookie} {
		f.cookie, f.tab = cookie, oldTab
		for _, request := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/view", nil},
			{"GET", "/api/events", nil},
			{"POST", "/api/commands", oldCommand},
			{"POST", "/api/heartbeat", map[string]any{"streamId": streamID, "screenReady": true}},
			{"POST", "/api/shutdown", map[string]any{}},
		} {
			if resp := f.request(request.method, request.path, request.body); resp.Code != 401 {
				t.Fatalf("old owner %s: %d %s", request.path, resp.Code, resp.Body)
			}
		}
	}
	f.cookie, f.tab = newCookie, newTab
	newStream, newID := f.openStream()
	if newStream.StatusCode != 200 || newID <= streamID {
		t.Fatalf("replacement stream: %d, generation %d", newStream.StatusCode, newID)
	}
	f.heartbeat(newID, true)
	if f.s.lab.state().Execution != "PAUSED" {
		t.Fatal("transfer resumed game without explicit action")
	}
	f.accepted(addressedControl(f.s.lab, "recovery-resume", "testResume", ""))
	if f.s.lab.state().Execution != "RUNNING" {
		t.Fatal("replacement cannot explicitly resume")
	}
}

func TestSessionRecoveryRequiresExistingCredential(t *testing.T) {
	f := newLabHTTPFixture(t)
	oldCookie, oldTab := f.cookie, f.tab
	for _, badHeader := range []string{"Origin", "Host"} {
		req := httptest.NewRequest("POST", f.s.BaseURL()+"api/session/recover", bytes.NewBufferString(`{}`))
		req.Header.Set("Origin", "http://"+f.s.host)
		req.AddCookie(f.cookie)
		if badHeader == "Host" {
			req.Host = "attacker.invalid"
		} else {
			req.Header.Set("Origin", "http://attacker.invalid")
		}
		resp := httptest.NewRecorder()
		f.s.handler().ServeHTTP(resp, req)
		if resp.Code != 403 {
			t.Fatalf("bad %s allowed transfer: %d", badHeader, resp.Code)
		}
	}
	f.cookie, f.tab = nil, ""
	for _, token := range []string{"", "wrong-bootstrap"} {
		if resp := f.request("POST", "/api/session/recover", map[string]string{"token": token}); resp.Code != 403 {
			t.Fatalf("unauthorized transfer: %d %s", resp.Code, resp.Body)
		}
	}
	f.cookie, f.tab = oldCookie, oldTab
	if resp := f.request("GET", "/api/view", nil); resp.Code != 200 {
		t.Fatal("rejected transfer revoked original owner")
	}
	f.cookie, f.tab = nil, ""
	f.recoverSession(map[string]string{"token": f.s.bootstrap})
	if resp := f.request("GET", "/api/view", nil); resp.Code != 200 {
		t.Fatal("bootstrap replacement cannot read view")
	}
}

type blockedCommandBody struct {
	io.Reader
	started chan struct{}
	release chan struct{}
}

func (b *blockedCommandBody) Read(p []byte) (int, error) {
	if b.started != nil {
		close(b.started)
		b.started = nil
		<-b.release
	}
	return b.Reader.Read(p)
}

func TestSessionRecoveryRejectsDelayedCommandBody(t *testing.T) {
	f := newLabHTTPFixture(t)
	f.accepted(command{Type: "startTestGame", CommandID: "recovery-inflight-create"})
	data, err := json.Marshal(addressedControl(f.s.lab, "recovery-inflight-name", "testName", "Успело сохраниться"))
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	body := &blockedCommandBody{Reader: bytes.NewReader(data), started: started, release: release}
	request := httptest.NewRequest("POST", f.s.BaseURL()+"api/commands", body)
	request.Header.Set("Origin", "http://"+f.s.host)
	request.Header.Set("X-Mafia-Tab", f.tab)
	request.AddCookie(f.cookie)
	commandDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response := httptest.NewRecorder()
		f.s.handler().ServeHTTP(response, request)
		commandDone <- response
	}()
	<-started // The old request passed its first auth check but stalled on input.
	recoveryDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { recoveryDone <- f.request("POST", "/api/session/recover", map[string]string{}) }()
	select {
	case response := <-recoveryDone:
		if response.Code != 200 {
			close(release)
			<-commandDone
			t.Fatalf("transfer failed: %d %s", response.Code, response.Body)
		}
	case <-time.After(time.Second):
		close(release)
		<-commandDone
		<-recoveryDone
		t.Fatal("stalled old request blocked transfer")
	}
	close(release)
	if response := <-commandDone; response.Code != 401 {
		t.Fatalf("old request acted after transfer: %d %s", response.Code, response.Body)
	}
	state := f.s.lab.state()
	if state.Execution != "PAUSED" || state.Players[0].Name != "" {
		t.Fatal("delayed old command changed the paused game")
	}
}

func TestSessionRecoveryDoesNotTransferAfterPauseWriteFailure(t *testing.T) {
	f := newLabHTTPFixture(t)
	f.accepted(command{Type: "startTestGame", CommandID: "recovery-failed-create"})
	oldCookie, oldTab := f.cookie.Value, f.tab
	if err := f.s.store.Close(); err != nil {
		t.Fatal(err)
	}
	resp := f.request("POST", "/api/session/recover", map[string]string{})
	if resp.Code != 500 {
		t.Fatalf("failed pause claimed transfer: %d %s", resp.Code, resp.Body)
	}
	if f.s.session != oldCookie || f.s.tabToken != oldTab || f.s.lab.state().Execution != "SAFETY_STOP" {
		t.Fatal("failed pause changed owner or kept game running")
	}
}

func TestRepeatedSessionRecoveryWithoutStreamStillPauses(t *testing.T) {
	f := newLabHTTPFixture(t)
	f.recoverSession(map[string]string{})
	f.accepted(command{Type: "startTestGame", CommandID: "recovery-between-streams"})
	f.recoverSession(map[string]string{})
	state := f.s.lab.state()
	saved, found, err := f.s.store.ActiveGame(context.Background())
	if err != nil || !found || state.Execution != "PAUSED" || saved.Execution != "PAUSED" {
		t.Fatalf("repeated transfer left game running: %s, saved=%s err=%v", state.Execution, saved.Execution, err)
	}
	f.rejectedUnchanged(addressedControl(f.s.lab, "recovery-no-stream-resume", "testResume", ""))
}
