package status

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

const notYetRefreshedError = "status not yet refreshed"

// OutputSource distinguishes device evidence from software defaults.
type OutputSource string

const (
	NotObserved  OutputSource = "not_observed"
	Disabled     OutputSource = "disabled"
	Observed     OutputSource = "observed"
	Acknowledged OutputSource = "acknowledged"
	Fallback     OutputSource = "fallback"
)

// ToolStatus is the shared in-memory representation returned by the admin API.
// revision is intentionally private so it is never serialized to the browser.
type ToolStatus struct {
	InterlockName string `json:"interlock_name"`
	IP            string `json:"ip"`
	Protocol      string `json:"protocol"`
	Port          int    `json:"port"`
	SwitchID      int    `json:"switch_id"`
	Enabled       bool   `json:"enabled"`
	Connected     bool   `json:"connected"`
	Output        bool   `json:"output"`
	Error         string `json:"error,omitempty"`

	OutputSource OutputSource `json:"output_source"`
	UpdatedAt    time.Time    `json:"updated_at,omitzero"`

	revision uint64
}

// Store holds the latest known state for every configured tool. Tool listener
// ports are used as keys because configuration validation makes them unique and
// the admin frontend already uses them as stable row identifiers.
type Store struct {
	mu       sync.RWMutex
	statuses map[int]ToolStatus
	order    []int
	next     atomic.Uint64
}

// New creates placeholder rows in configuration order. Enabled tools start in
// the configured safe state until normal FBS traffic or a manual refresh records
// a result. Disabled tools remain visible but do not report an error.
func New(cfg config.Config, safeOutput bool) *Store {
	store := &Store{
		statuses: make(map[int]ToolStatus, len(cfg.Tools)),
		order:    make([]int, 0, len(cfg.Tools)),
	}

	for _, tool := range cfg.Tools {
		row := Placeholder(tool, safeOutput)

		if _, exists := store.statuses[tool.Port]; !exists {
			store.order = append(store.order, tool.Port)
		}
		store.statuses[tool.Port] = row
	}

	return store
}

// NextRevision is called at device admission, once per attempt. Keep it
// independent of the snapshot lock. Callers publish after releasing the device
// slot, so Record must compare revisions even for two FBS requests.
func (s *Store) NextRevision() uint64 {
	return s.next.Add(1)
}

// Placeholder describes a configured tool before any device result exists.
func Placeholder(tool config.Tool, safeOutput bool) ToolStatus {
	row := toolStatus(tool)
	row.OutputSource = Disabled
	if tool.Enabled {
		row.OutputSource = NotObserved
		row.Output = safeOutput
		row.Error = notYetRefreshedError
	}
	return row
}

// RecordSuccess records an independently observed Switch.GetStatus result.
func (s *Store) RecordSuccess(
	tool config.Tool,
	output bool,
	revision uint64,
) {
	s.recordSuccess(tool, output, revision, Observed)
}

// RecordAcknowledgment records the requested state accepted by Switch.Set.
// The device has not independently reported the resulting output.
func (s *Store) RecordAcknowledgment(tool config.Tool, output bool, revision uint64) {
	s.recordSuccess(tool, output, revision, Acknowledged)
}

func (s *Store) recordSuccess(tool config.Tool, output bool, revision uint64, source OutputSource) {
	row := toolStatus(tool)
	row.OutputSource = source
	row.Connected = true
	row.Output = output
	s.Record(row, revision)
}

// RecordFailure records a failed Shelly operation using the configured safe
// output. A nil error is accepted defensively and leaves Error empty.
func (s *Store) RecordFailure(
	tool config.Tool,
	safeOutput bool,
	err error,
	revision uint64,
) {
	row := toolStatus(tool)
	row.OutputSource = Fallback
	row.Output = safeOutput
	if err != nil {
		row.Error = err.Error()
	}
	s.Record(row, revision)
}

// Record publishes evidence and output together. Cache reads and rejected
// revisions must never advance the timestamp of the last accepted result.
func (s *Store) Record(row ToolStatus, revision uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	current, exists := s.statuses[row.Port]
	if exists && revision < current.revision {
		return
	}

	if !exists {
		s.order = append(s.order, row.Port)
	}

	switch row.OutputSource {
	case Observed, Acknowledged, Fallback:
		row.UpdatedAt = time.Now().UTC()
	}
	row.revision = revision
	s.statuses[row.Port] = row
}

// Snapshot returns an independent slice in configuration order.
func (s *Store) Snapshot() []ToolStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]ToolStatus, 0, len(s.order))
	for _, port := range s.order {
		if row, exists := s.statuses[port]; exists {
			result = append(result, row)
		}
	}
	return result
}

func toolStatus(tool config.Tool) ToolStatus {
	return ToolStatus{
		InterlockName: tool.InterlockName,
		IP:            tool.IP,
		Protocol:      config.ToolProtocol(tool),
		Port:          tool.Port,
		SwitchID:      tool.SwitchID,
		Enabled:       tool.Enabled,
	}
}
