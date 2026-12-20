package main

import (
	"agent-orchestrator/internal/runstate"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRunIdentity(t *testing.T) {
	old, log, bin := appDir, logPath, binaryPath
	defer func() { appDir, logPath, binaryPath = old, log, bin }()
	appDir = t.TempDir()
	logPath = filepath.Join(appDir, "agent.log")
	binaryPath = filepath.Join(appDir, "fake")
	buf, e := os.ReadFile("/usr/bin/sleep")
	if e != nil {
		t.Fatal(e)
	}
	if err := os.WriteFile(binaryPath, buf, 0700); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	replies := make(chan *httptest.ResponseRecorder, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			runHandler(w, httptest.NewRequest("POST", "/api/run", strings.NewReader(`{"goal":"1"}`)))
			replies <- w
		}()
	}
	wg.Wait()
	close(replies)
	var state runstate.State
	accepted := 0
	for w := range replies {
		if w.Code == 200 {
			accepted++
			if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
				t.Fatal(err)
			}
		}
	}
	if accepted != 1 || state.ID == "" || state.ID != runstate.Read(appDir).ID {
		t.Fatal("missing id")
	}
	for _, handler := range []http.HandlerFunc{statusHandler, studioFilesHandler, studioLogHandler} {
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest("GET", "/?run_id=stale", nil))
		if w.Code != 409 {
			t.Fatalf("stale run %d", w.Code)
		}
	}
	w := httptest.NewRecorder()
	studioFilesHandler(w, httptest.NewRequest("GET", "/?run_id="+state.ID, nil))
	if w.Code != 409 {
		t.Fatal("previous project exposed")
	}
}

func TestDashboardMonitorOnly(t *testing.T) {
	w := httptest.NewRecorder()
	indexHandler(w, httptest.NewRequest("GET", "/", nil))
	page := w.Body.String()
	for _, s := range []string{"goal-input", "run-btn", "/api/run", "<form", "<button", "<input"} {
		if strings.Contains(page, s) {
			t.Errorf("unexpected launch control: %s", s)
		}
	}
	for _, s := range []string{"server-info", "agent-info", "log-tail", "/api/status", "setInterval(refresh"} {
		if !strings.Contains(page, s) {
			t.Errorf("missing monitoring feature: %s", s)
		}
	}
	for key, value := range map[string]string{"Origin": "http://127.0.0.1:8091", "Sec-Fetch-Site": "same-origin"} {
		req := httptest.NewRequest("POST", "/api/run", strings.NewReader("{}"))
		req.Header.Set(key, value)
		res := httptest.NewRecorder()
		runHandler(res, req)
		if res.Code != http.StatusForbidden {
			t.Errorf("%s: got %d", key, res.Code)
		}
	}
}
