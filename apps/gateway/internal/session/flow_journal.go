package session

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// A bounded window per gateway instance and release. Do not mix rollouts,
// store identifiers, add per-packet I/O or query PostgreSQL for a percentile.
// Only a completed pair schedules a write, with at most one pending timer.
type flowJournal struct {
	writer      sync.Mutex
	path, build string
	// Protected by flowWindow.mu.
	timer                          *time.Timer
	pending, closed, saved, failed bool
}

type flowDisk struct {
	Build   string        `json:"build"`
	Metrics []string      `json:"metrics"`
	Groups  [][][]float64 `json:"rows"`
}

const maxFlowFile = 256 << 10

// RetainFlowSummary is called once at startup, before accepting sessions.
// Deployments without a stable instance or release use RAM only.
func (m *Manager) RetainFlowSummary(dir, instance, release string) {
	if dir == "" || instance == "" || release == "" || release == "development" {
		return
	}
	id := sha256.Sum256([]byte(instance))
	rev := sha256.Sum256([]byte(release))
	j := &flowJournal{path: filepath.Join(dir, fmt.Sprintf(".call-flow-%x.json", id[:12])), build: fmt.Sprintf("%x", rev[:16])}
	w := &m.flows
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.store != nil || len(w.rows[0])+len(w.rows[1]) != 0 {
		return
	}
	w.store = j
	info, err := os.Lstat(j.path)
	if os.IsNotExist(err) {
		return
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFlowFile {
		log.Print("flow_summary invalid snapshot, using memory")
		return
	}
	f, err := os.Open(j.path)
	if err != nil {
		log.Print("flow_summary restore failed, using memory")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFlowFile+1))
	var disk flowDisk
	if err != nil || len(data) > maxFlowFile || json.Unmarshal(data, &disk) != nil {
		log.Print("flow_summary invalid snapshot, using memory")
		return
	}
	if j.build != disk.Build || !slices.Equal(flowMetrics[:], disk.Metrics) {
		return
	}
	rows, ok := disk.rows(time.Now().UnixMilli())
	if !ok {
		log.Print("flow_summary invalid rows, using memory")
		return
	}
	w.rows = rows
	j.saved = true
}

func (d flowDisk) rows(now int64) ([2][]flowRow, bool) {
	var out [2][]flowRow
	if len(d.Groups) != len(out) {
		return out, false
	}
	for k, group := range d.Groups {
		if len(group) > flowCapacity {
			return out, false
		}
		for _, a := range group {
			if len(a) != flowMetricCount+1 || a[0] <= 0 || a[0] > float64(now+60000) || math.Trunc(a[0]) != a[0] {
				return out, false
			}
			r := flowRow{ended: int64(a[0])}
			for i, n := range a[1:] {
				if n != -1 && !(n >= 0 && n <= float64(7*24*time.Hour/time.Millisecond)) {
					return out, false
				}
				r.values[i] = n
			}
			out[k] = append(out[k], r)
		}
	}
	return out, true
}

// The writer serializes a small immutable copy, never holding the session
// manager or window lock over file operations. Persist in eviction order.
func (w *flowWindow) checkpoint(j *flowJournal) {
	j.writer.Lock()
	defer j.writer.Unlock()
	w.mu.Lock()
	if !j.pending {
		w.mu.Unlock()
		return
	}
	j.pending = false
	rows := [2][]flowRow{slices.Clone(w.rows[0]), slices.Clone(w.rows[1])}
	next := w.next
	w.mu.Unlock()
	d := flowDisk{Build: j.build, Metrics: flowMetrics[:], Groups: make([][][]float64, len(rows))}
	for k, group := range rows {
		for i := range group {
			r := group[(i+next[k])%len(group)]
			a := make([]float64, 1, flowMetricCount+1)
			a[0] = float64(r.ended)
			d.Groups[k] = append(d.Groups[k], append(a, r.values[:]...))
		}
	}
	err := j.save(d)
	w.mu.Lock()
	warn := err != nil && !j.failed
	j.saved, j.failed = err == nil, err != nil
	w.mu.Unlock()
	if warn {
		log.Print("flow_summary snapshot write failed, using memory")
	}
}
func (j *flowJournal) save(d flowDisk) error {
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if len(data) > maxFlowFile {
		return fmt.Errorf("flow_summary too large")
	}
	f, err := os.CreateTemp(filepath.Dir(j.path), ".call-flow-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), j.path)
}

func (w *flowWindow) close() {
	w.mu.Lock()
	j := w.store
	if j != nil {
		j.closed = true
		if j.timer != nil {
			j.timer.Stop()
		}
	}
	w.mu.Unlock()
	if j != nil {
		w.checkpoint(j)
	}
}
