package httpapi

import (
	"bufio"
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func (f *labHTTPFixture) openStream() (*http.Response, uint64) {
	f.t.Helper()
	req, err := http.NewRequest("GET", f.s.BaseURL()+"api/events", nil)
	if err != nil {
		f.t.Fatal(err)
	}
	req.AddCookie(f.cookie)
	req.Header.Set("X-Mafia-Tab", f.tab)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { resp.Body.Close() })
	id, _ := strconv.ParseUint(resp.Header.Get("X-Mafia-Stream"), 10, 64)
	if resp.StatusCode == 200 {
		if _, err := bufio.NewReader(resp.Body).ReadString('\n'); err != nil {
			f.t.Fatal(err)
		}
	}
	return resp, id
}

func (f *labHTTPFixture) heartbeat(id uint64, ready bool) {
	f.t.Helper()
	resp := f.request("POST", "/api/heartbeat", map[string]any{"streamId": id, "screenReady": ready})
	if resp.Code != 200 {
		f.t.Fatalf("heartbeat: %d %s", resp.Code, resp.Body)
	}
}

func TestEventStreamDisconnectPausesDespiteHeartbeat(t *testing.T) {
	f := newLabHTTPFixture(t)
	stream, id := f.openStream()
	if stream.StatusCode != 200 {
		t.Fatal(stream.StatusCode)
	}
	startVotingGame(t, f)
	l := f.s.lab
	w := l.state().Current()
	if err := l.finishCue(context.Background(), "screen-first-cue", w.ID, w.CueID); err != nil {
		t.Fatal(err)
	}
	deadline := l.state().Current().DeadlineMS
	stream.Body.Close()
	limit := time.Now().Add(time.Second)
	for time.Now().Before(limit) && l.state().Execution == "RUNNING" {
		f.heartbeat(id, true)
		time.Sleep(10 * time.Millisecond)
	}
	if l.state().Execution != "PAUSED" {
		t.Fatal("closed SSE left game running with live heartbeat")
	}
	paused := l.state()
	l.tick(context.Background(), time.UnixMilli(deadline+1000))
	if l.state().Revision != paused.Revision {
		t.Fatal("disconnected screen advanced past the old deadline")
	}
	f.rejectedUnchanged(addressedControl(l, "resume-without-screen", "testResume", ""))
	saved, found, err := f.s.store.ActiveGame(context.Background())
	if err != nil || !found || saved.Execution != "PAUSED" {
		t.Fatalf("disconnect pause not persisted: %v", err)
	}
	newStream, newID := f.openStream()
	if newStream.StatusCode != 200 {
		t.Fatal(newStream.StatusCode)
	}
	f.heartbeat(newID, true)
	if l.state().Execution != "PAUSED" {
		t.Fatal("SSE reconnect automatically resumed the game")
	}
	if l.project().Fault != "" {
		t.Fatal("restored SSE still shows a connection fault")
	}
	f.accepted(addressedControl(l, "explicit-screen-resume", "testResume", ""))
	f.heartbeat(id, false)
	if l.state().Execution != "RUNNING" {
		t.Fatal("old stream heartbeat paused its replacement")
	}
}

func TestStalledScreenHeartbeatPausesOpenStream(t *testing.T) {
	f := newLabHTTPFixture(t)
	stream, id := f.openStream()
	if stream.StatusCode != 200 {
		t.Fatal(stream.StatusCode)
	}
	f.accepted(command{Type: "startTestGame", CommandID: "create-stalled-screen"})
	f.heartbeat(id, false)
	if f.s.lab.state().Execution != "PAUSED" {
		t.Fatal("unhealthy screen heartbeat did not pause an open SSE connection")
	}
	f.heartbeat(id, true)
	if f.s.lab.state().Execution != "PAUSED" {
		t.Fatal("healthy heartbeat resumed the game automatically")
	}
	if f.s.lab.project().Fault != "" {
		t.Fatal("healthy screen still reports its resolved fault")
	}
	f.s.lab.mu.Lock()
	f.s.lab.fault = "независимая ошибка ввода"
	f.s.lab.mu.Unlock()
	f.heartbeat(id, true)
	if f.s.lab.project().Fault != "независимая ошибка ввода" {
		t.Fatal("healthy screen erased an unrelated fault")
	}
}

func TestRejectedSecondStreamDoesNotPauseGame(t *testing.T) {
	f := newLabHTTPFixture(t)
	stream, id := f.openStream()
	if stream.StatusCode != 200 {
		t.Fatal(stream.StatusCode)
	}
	f.accepted(command{Type: "startTestGame", CommandID: "create-single-stream"})
	second, _ := f.openStream()
	if second.StatusCode != 409 {
		t.Fatalf("second stream status %d", second.StatusCode)
	}
	f.heartbeat(id, true)
	if f.s.lab.state().Execution != "RUNNING" {
		t.Fatal("rejected second stream affected its live owner")
	}
}
