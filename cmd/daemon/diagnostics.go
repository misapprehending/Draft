package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	dl "draft/internal/downloader"
)

type event struct {
	Time              time.Time
	ID, Stage, Detail string
}

type diagnostics struct {
	sync.Mutex
	entries     []event
	loaded      bool
	writeFailed bool
}

// Keep disk I/O independent of the queue lock. Only fixed messages, numeric
// measurements and validated job IDs belong here, never requests or raw errors.
func (m *manager) diagnostic(id, stage, detail string) response {
	if m.Staging == "" {
		return fail("Diagnostics unavailable")
	}
	d := &m.log
	d.Lock()
	defer d.Unlock()
	path := filepath.Join(m.Staging, "diagnostics.json")
	if !d.loaded {
		b, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) || err == nil && json.Unmarshal(b, &d.entries) != nil {
			return fail("Diagnostics unreadable")
		}
		d.loaded = true
	}
	if stage != "" && validID.MatchString(id) {
		d.entries = append(d.entries, event{time.Now().UTC(), id, stage, detail})
		if len(d.entries) > 500 {
			d.entries = d.entries[len(d.entries)-500:]
		}
		d.writeFailed = dl.Save(path, d.entries) != nil
		return response{}
	}
	out := response{OK: true, Events: append([]event(nil), d.entries...)}
	if d.writeFailed {
		out.Error = "Diagnostics could not be saved"
	}
	return out
}

func (m *manager) record(j *job, stage, detail string) {
	if !j.private {
		m.diagnostic(j.ID, stage, detail)
	}
}

func (m *manager) recordResult(j *job, stage string, err error) {
	if j.private {
		return
	}
	detail := "complete"
	if err != nil {
		detail = dl.FailureReason(err)
	}
	m.record(j, stage, fmt.Sprintf("%s (%d/%d bytes)", detail, j.Done, j.Size))
}
