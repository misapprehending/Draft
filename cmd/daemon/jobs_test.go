package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"draft/internal/ipc"
	"golang.org/x/sys/windows"
)

func TestLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	m := manager{ctx: ctx, config: config{Downloads: t.TempDir(), Staging: t.TempDir(), Owner: ipc.User(windows.GetCurrentProcessToken())}}
	m.load()
	defer func() { cancel(); m.wg.Wait() }()
	m.settings.ThresholdMiB = 0
	m.settings.DelayMS = 5
	content := bytes.Repeat([]byte("test"), 128000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", "\"version\"")
		http.ServeContent(w, r, "asset", time.Time{}, bytes.NewReader(content))
	}))
	defer server.Close()
	token, e := ipc.ProcessToken(uint32(os.Getpid()))
	if e != nil {
		t.Fatal(e)
	}
	defer token.Close()
	for i := range 2 {
		r := request{Op: "prepare", ID: fmt.Sprintf("%032x", i), Private: i == 1, Name: "asset.bin"}
		prefix := ""
		if r.Private {
			prefix = "private/"
			r.Op = prefix + "prepare"
			r.Profile = "chrome/" + strings.Repeat("a", 32)
		}
		r.Source.URL = server.URL
		r.Source.Scope = "default"
		if v := m.handle(r, token); !v.OK || v.State != "ready" {
			t.Fatal(v)
		}
		if len(m.handle(request{Op: prefix + "list", Private: r.Private, Profile: r.Profile}, 0).Jobs) != 0 {
			t.Fatal("prepared job visible")
		}
		r.Op = prefix + "commit"
		if !m.handle(r, 0).OK {
			t.Fatal("commit")
		}
		m.wg.Wait()
		r.Op = prefix + "status"
		if v := m.handle(r, 0); v.State != "complete" {
			t.Fatal(v)
		}
		if r.Private {
			r.Profile = "firefox/" + strings.Repeat("a", 32)
			if m.handle(r, 0).OK {
				t.Fatal("private completion leaked")
			}
		}
		for _, entry := range m.handle(request{Op: "diagnostics"}, 0).Events {
			if entry.ID == fmt.Sprintf("%032x", 1) {
				t.Fatal("private diagnostics leak")
			}
		}
		if len(m.history) != 1 {
			t.Fatal("private history leak")
		}
	}
	for _, name := range []string{"asset.bin", "asset (1).bin"} {
		p := filepath.Join(m.Downloads, name)
		b, e := os.ReadFile(p)
		if e != nil || !bytes.Equal(b, content) {
			t.Fatal(name, e)
		}
		zone, e := os.ReadFile(p + ":Zone.Identifier")
		if e != nil || !strings.Contains(string(zone), "ZoneId=3") {
			t.Fatal("missing internet zone")
		}
	}
}
func TestUnknownSize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
	}))
	defer srv.Close()
	m := manager{ctx: t.Context()}
	r := request{ID: strings.Repeat("a", 32), Name: "asset", Op: "prepare", Size: -1}
	r.Source.URL = srv.URL
	r.Source.Scope = "default"
	if m.handle(r, 0).OK || len(m.jobs) > 0 {
		t.Fatal("accepted unknown length")
	}
}

func TestPrivateOwnership(t *testing.T) {
	owner := "chrome/" + strings.Repeat("a", 32)
	j := &job{view: view{ID: "example", State: "paused"}, private: true, profile: owner}
	m := manager{jobs: []*job{j}}
	if m.handle(request{Private: true, Op: "list"}, 0).OK {
		t.Fatal("accepted legacy private request")
	}
	for _, profile := range []string{"", "chrome/" + strings.Repeat("b", 32), "firefox/" + strings.Repeat("a", 32), owner} {
		prefix := ""
		if profile != "" {
			prefix = "private/"
		}
		r := request{Private: profile != "", Profile: profile, Op: prefix + "list", ID: j.ID}
		if got := m.handle(r, 0); !got.OK || (len(got.Jobs) == 1) != (profile == owner) {
			t.Fatal(profile, got)
		}
		if profile != owner {
			for _, op := range []string{"cancel", "pause", "resume", "retry", "abort", "commit", "status"} {
				r.Op = prefix + op
				if m.handle(r, 0).OK {
					t.Fatal(profile, op)
				}
			}
		}
	}
}

func TestDiagnostics(t *testing.T) {
	m := manager{ctx: t.Context(), config: config{Staging: t.TempDir()}}
	m.load()
	m.settings.ThresholdMiB = 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			w.Header().Set("Content-Length", "600000")
			w.Header().Set("Accept-Ranges", "bytes")
			return
		}
		http.Error(w, "sensitive", 429)
	}))
	defer server.Close()
	r := request{ID: strings.Repeat("a", 32), Op: "prepare", Name: "sensitive.bin"}
	r.Source.URL = server.URL + "/sensitive"
	r.Source.Headers = map[string]string{"Cookie": "sensitive"}
	r.Source.Scope = "default"
	if v := m.handle(r, 0); !v.OK {
		t.Fatal(v)
	}
	r.Op = "commit"
	if v := m.handle(r, 0); !v.OK {
		t.Fatal(v)
	}
	m.wg.Wait()
	restarted := manager{config: m.config}
	events := restarted.handle(request{Op: "diagnostics"}, 0).Events
	if len(events) < 4 || !strings.Contains(fmt.Sprint(events), "worker 1: HTTP 429") || !strings.Contains(events[len(events)-1].Detail, "HTTP 429") || strings.Contains(fmt.Sprint(events), "sensitive") {
		t.Fatal(events)
	}
	if restarted.handle(request{Op: "private/diagnostics", Private: true, Profile: "firefox/" + r.ID}, 0).OK {
		t.Fatal("private access")
	}
	restarted.log.entries = make([]event, 500)
	restarted.diagnostic(r.ID, "prepare", "ready")
	if len(restarted.log.entries) != 500 || restarted.log.entries[499].ID != r.ID {
		t.Fatal("retention")
	}
}
