package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	dl "draft/internal/downloader"
	"golang.org/x/sys/windows"
)

type config struct {
	Downloads string `json:"downloads_dir"`
	Staging   string `json:"staging_dir"`
	Owner     string `json:"owner_sid"`
}
type request struct {
	Op, ID, Name, Profile string
	Private               bool
	Size                  int64
	Source                dl.Source
	Settings              dl.Settings
}
type view struct {
	ID, Name, State string
	Size, Done      int64
	Chunks          []dl.Chunk
}
type job struct {
	view
	src     dl.Source
	remote  dl.Remote
	dir     string
	private bool
	profile string
	token   windows.Token
	stop    context.CancelFunc
	expires time.Time
}
type manager struct {
	log diagnostics
	sync.Mutex
	config
	ctx       context.Context
	wg        sync.WaitGroup
	settings  dl.Settings
	jobs      []*job
	history   []view
	running   int
	completed map[string]time.Time
}
type response struct {
	Events       []event `json:",omitempty"`
	OK           bool
	Error, State string
	Settings     dl.Settings
	Jobs         []view
}

func fail(msg string) response { return response{Error: msg} }

var validProfile = regexp.MustCompile("^(chrome|firefox)/[a-f0-9]{32}$")

// Keep profile ownership independent of source credentials, which can be cleared.
func (j *job) visible(r request) bool {
	return j.private == r.Private && j.profile == r.Profile
}

var validID = regexp.MustCompile("^[a-f0-9]{32}$")

func (m *manager) find(id string) *job {
	for _, j := range m.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}
func (m *manager) prepare(r request, t windows.Token) response {
	if !validID.MatchString(r.ID) || !dl.ValidName(r.Name) || r.Source.Scope == "" {
		return fail("Unsupported download")
	}
	remote, e := dl.Probe(m.ctx, r.Source)
	if e != nil {
		return fail(dl.ProbeReason(e))
	}
	if remote.Size < 0 && r.Size > 0 {
		remote.Size = r.Size
	}
	m.Lock()
	defer m.Unlock()
	if remote.Size < 0 {
		return fail("Unknown download size")
	}
	if remote.Size <= int64(m.settings.ThresholdMiB)<<20 {
		return fail("Probed size below or at threshold")
	}
	if r.Size > 0 && remote.Size != r.Size {
		return fail("Browser and server sizes differ")
	}
	if m.ctx.Err() != nil || len(m.jobs) >= 128 {
		return fail("Queue full")
	}
	if j := m.find(r.ID); j != nil {
		return fail("Duplicate ID")
	}
	key := dl.Identity(r.Source, remote)
	if r.Private {
		key = "private-" + r.ID
	} else if remote.Tag == "" {
		key = "single-" + r.ID
	}
	dir := filepath.Join(m.Staging, key)
	for _, old := range m.jobs {
		if old.dir == dir && old.State != "needs_reauth" && old.State != "failed" {
			return fail("Already active")
		}
	}
	var token windows.Token
	if t != 0 {
		if e = windows.DuplicateTokenEx(t, windows.TOKEN_IMPERSONATE|windows.TOKEN_QUERY, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &token); e != nil {
			return fail("User token unavailable")
		}
	}
	j := &job{view: view{ID: r.ID, Name: r.Name, State: "ready", Size: remote.Size}, src: r.Source, remote: remote, private: r.Private, profile: r.Profile, dir: dir, token: token, expires: time.Now().Add(time.Minute)}
	m.jobs = append(m.jobs, j)
	return response{OK: true, State: j.State}
}
func (m *manager) remove(j *job, clean bool) {
	for i, x := range m.jobs {
		if x == j {
			m.jobs = append(m.jobs[:i], m.jobs[i+1:]...)
			if j.token != 0 {
				j.token.Close()
			}
			if clean {
				_ = os.RemoveAll(j.dir)
			}
			return
		}
	}
}
func (m *manager) handle(r request, t windows.Token) response {
	// Distinct operation names prevent old services from handling scoped jobs
	// as globally visible private transfers.
	if r.Private {
		if !strings.HasPrefix(r.Op, "private/") || !validProfile.MatchString(r.Profile) {
			return fail("Private profile required")
		}
		r.Op = strings.TrimPrefix(r.Op, "private/")
	} else if r.Profile != "" {
		return fail("Unexpected profile")
	}
	if r.Op == "prepare" {
		out := m.prepare(r, t)
		if !r.Private && validID.MatchString(r.ID) {
			detail := out.Error
			if out.OK {
				detail = "ready"
			}
			m.diagnostic(r.ID, "prepare", detail)
		}
		return out
	}
	if r.Op == "diagnostics" && !r.Private {
		return m.diagnostic("", "", "")
	}
	m.Lock()
	defer m.Unlock()
	out := response{OK: true, Settings: m.settings}
	switch r.Op {
	case "settings":
		if !r.Settings.Valid() || dl.Save(filepath.Join(m.Staging, "settings.json"), r.Settings) != nil {
			return fail("Invalid settings or write failure")
		}
		m.settings = r.Settings
		m.schedule()
		out.Settings = m.settings
		return out
	case "list":
		for _, j := range m.jobs {
			if j.visible(r) && j.State != "ready" {
				out.Jobs = append(out.Jobs, j.view)
			}
		}
		if !r.Private {
			out.Jobs = append(out.Jobs, m.history...)
		}
		return out
	}
	if deadline, ok := m.completed[r.Profile+":"+r.ID]; ok && time.Now().Before(deadline) && (r.Op == "status" || r.Op == "commit") {
		return response{OK: true, State: "complete"}
	}
	j := m.find(r.ID)
	if j == nil || !j.visible(r) {
		return fail("Unknown job")
	}
	switch r.Op {
	case "status":
	case "commit":
		if j.State == "ready" {
			for _, old := range append([]*job(nil), m.jobs...) {
				if old != j && old.dir == j.dir {
					m.remove(old, false)
				}
			}
			j.State = "queued"
		}
	case "abort":
		if j.State == "ready" {
			m.remove(j, false)
		} else if j.stop != nil {
			j.State = "canceling"
			j.stop()
		} else {
			m.remove(j, true)
		}
	case "pause":
		if j.State == "queued" {
			j.State = "paused"
		} else if j.State == "running" {
			j.State = "pausing"
			j.stop()
		}
	case "resume", "retry":
		if j.State != "failed" && j.State != "paused" {
			return fail("Cannot resume")
		}
		for _, other := range m.jobs {
			if other != j && other.dir == j.dir {
				return fail("New handoff pending")
			}
		}
		j.State = "queued"
	case "cancel":
		if j.stop != nil {
			j.State = "canceling"
			j.stop()
		} else {
			for _, other := range m.jobs {
				if other != j && other.dir == j.dir {
					return fail("New handoff pending")
				}
			}
			m.remove(j, j.State != "ready")
		}
	default:
		return fail("Invalid action")
	}
	m.schedule()
	out.State = j.State
	return out
}
func (m *manager) schedule() {
	for _, j := range m.jobs {
		if m.running >= m.settings.Concurrent || m.ctx.Err() != nil {
			return
		}
		if j.State != "queued" {
			continue
		}
		ctx, cancel := context.WithCancel(m.ctx)
		j.stop = cancel
		j.State = "running"
		m.running++
		m.wg.Add(1)
		go m.run(ctx, j, m.settings)
	}
}
func (m *manager) run(ctx context.Context, j *job, s dl.Settings) {
	defer m.wg.Done()
	tr := dl.Transfer{Resume: j.Chunks, Source: j.src, Remote: j.remote, Dir: j.dir, Private: j.private, Settings: s, Report: func(ch []dl.Chunk) {
		m.Lock()
		defer m.Unlock()
		j.Chunks = ch
		j.Done = 0
		for _, c := range ch {
			j.Done += c.Next - c.Start
		}
	}}
	tr.Diagnose = func(detail string) { m.record(j, "transfer", detail) }
	stage := "transfer"
	e := tr.Run(ctx)
	var name string
	if e == nil {
		stage = "publish"
		name, e = dl.Publish(ctx, j.token, m.Owner, filepath.Join(j.dir, "data.part"), m.Downloads, j.Name, j.Size)
	}
	m.recordResult(j, stage, e)
	m.Lock()
	defer m.Unlock()
	j.stop()
	j.stop = nil
	m.running--
	switch {
	case e == nil:
		m.completed[j.profile+":"+j.ID] = time.Now().Add(time.Minute)
		j.State = "complete"
		j.Name = name
		j.Done = j.Size
		j.Chunks = nil
		if !j.private {
			m.history = append([]view{j.view}, m.history...)
			m.history = m.history[:min(100, len(m.history))]
			_ = dl.Save(filepath.Join(m.Staging, "history.json"), m.history)
		}
		m.remove(j, true)
	case j.State == "canceling":
		m.remove(j, true)
	case j.State == "pausing":
		j.State = "paused"
	default:
		j.State = "failed"
		if errors.Is(e, dl.ErrAuth) {
			j.State = "needs_reauth"
			j.src = dl.Source{}
			j.remote = dl.Remote{}
		}
		if j.private {
			j.Chunks = nil
			j.Done = 0
			_ = os.RemoveAll(j.dir)
		}
	}
	m.schedule()
}
func (m *manager) load() {
	m.completed = make(map[string]time.Time)
	m.settings = dl.Settings{Workers: 6, DelayMS: 200, ThresholdMiB: 10, Concurrent: 2}
	var s dl.Settings
	b, _ := os.ReadFile(filepath.Join(m.Staging, "settings.json"))
	if json.Unmarshal(b, &s) == nil && s.Valid() {
		m.settings = s
	}
	b, _ = os.ReadFile(filepath.Join(m.Staging, "history.json"))
	_ = json.Unmarshal(b, &m.history)
	items, _ := os.ReadDir(m.Staging)
	for _, item := range items {
		if regexp.MustCompile("^(private|single)-[a-f0-9]{32}$").MatchString(item.Name()) {
			_ = os.RemoveAll(filepath.Join(m.Staging, item.Name()))
		}
	}
}
func (m *manager) expire() {
	m.Lock()
	for id, deadline := range m.completed {
		if time.Now().After(deadline) {
			delete(m.completed, id)
		}
	}
	defer m.Unlock()
	for _, j := range append([]*job(nil), m.jobs...) {
		if j.State == "ready" && time.Now().After(j.expires) {
			m.remove(j, false)
		}
	}
}
