package session

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestFlowJournalKeepsOnlyBoundedReleaseMetrics(t *testing.T) {
	dir := t.TempDir()
	open := func(instance, version string) *Manager {
		m := &Manager{}
		m.RetainFlowSummary(dir, instance, version)
		t.Cleanup(func() { _ = m.Close() })
		return m
	}
	m := open("test/instance", "first")
	ended := time.Now().Add(-time.Second).UnixMilli()
	add := func(m *Manager, k, n int) {
		row := flowRow{ended: ended + int64(n), values: flowValues(nil, false)}
		row.values[flowLiveGap] = float64(n)
		m.flows.add(k, row)
	}
	for i := 0; i < 19; i++ {
		add(m, 0, i)
	}
	for i := 0; i < flowCapacity+3; i++ {
		add(m, 1, i)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if len(m.flows.rows[1]) != flowCapacity {
		t.Fatal("unbounded")
	}
	path := m.flows.store.path
	b, err := os.ReadFile(path)
	if err != nil || len(b) > maxFlowFile || bytes.Contains(b, []byte("test/instance")) || bytes.Contains(b, []byte("first")) {
		t.Fatal("unsafe file")
	}
	if fi, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0600 {
		t.Fatal("unsafe permissions")
	}
	n := open("test/instance", "first")
	d := n.FlowSummary()
	if !d.Retained || d.Direct.Calls != flowCapacity || d.Direct.Earliest != ended+3 || d.Queue.Metrics["liveMaxGap"].P95 != nil || d.Queue.Metrics["actionFrame"].N != 0 {
		t.Fatal("bad restore")
	}
	add(n, 0, 19)
	add(n, 1, flowCapacity+3)
	n.flows.checkpoint(n.flows.store)
	next := open("test/instance", "first").FlowSummary()
	if next.Direct.Earliest != ended+4 || next.Queue.Calls != 20 || next.Queue.Metrics["liveMaxGap"].P95 == nil || *next.Queue.Metrics["liveMaxGap"].P95 != 18 {
		t.Fatal("bad rank or eviction order")
	}
	for _, other := range []*Manager{open("test/instance", "second"), open("other", "first"), open("test/instance", "development")} {
		if d := other.FlowSummary(); d.Queue.Calls != 0 || d.Direct.Calls != 0 || d.Retained {
			t.Fatal("mixed instances or builds")
		}
	}
	if err := os.WriteFile(path, []byte("{partial"), 0600); err != nil {
		t.Fatal(err)
	}
	restored := open("test/instance", "first")
	if restored.FlowSummary().Queue.Calls != 0 {
		t.Fatal("accepted partial file")
	}
	if names, err := os.ReadDir(dir); err != nil || len(names) != 1 {
		t.Fatal("unexpected files")
	}
}
func TestFlowJournalReadOnlyFallback(t *testing.T) {
	m := &Manager{}
	m.RetainFlowSummary(filepath.Join(t.TempDir(), "missing"), "dev", "one")
	m.flows.add(0, flowRow{ended: 11})
	_ = m.Close()
	if d := m.FlowSummary(); d.Retained || d.Queue.Calls != 1 {
		t.Fatal("lost RAM statistics")
	}
}
