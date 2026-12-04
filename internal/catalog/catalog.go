// Package catalog persists the durable records that make a backup usable after a
// schedule has changed or been deleted.  It deliberately contains no secrets.
package catalog

import (
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"acrynite-cli/internal/config"
)

const (
	TypeLogical  = "logical"
	TypePhysical = "physical"

	// Backup lifecycle states.
	StatusPending    = "pending"    // catalogued, work not started yet
	StatusRunning    = "running"    // dump/basebackup in progress
	StatusCompleted  = "completed"  // artifact produced, checksummed and manifested
	StatusFailed     = "failed"     // the run returned an error
	StatusIncomplete = "incomplete" // the run was interrupted and never finished; not restorable

	// DefaultRunningGrace is how long a backup may stay in pending/running before
	// ReconcileRunning treats it as an interrupted (incomplete) run.
	DefaultRunningGrace = 6 * time.Hour
)

type StorageLocator struct {
	Profile  string `json:"profile,omitempty"`
	Provider string `json:"provider"`
	Bucket   string `json:"bucket,omitempty"`
	Prefix   string `json:"prefix,omitempty"`
	Artifact string `json:"artifact"`
	Manifest string `json:"manifest,omitempty"`
}

// Manifest is the source of truth for one backup run.  It is also written next
// to the artifact; the local catalog is an index, not the only copy.
type Manifest struct {
	ID                string          `json:"id"`
	Type              string          `json:"type"`
	Status            string          `json:"status"`
	Database          string          `json:"database"`
	Label             string          `json:"label,omitempty"`
	Schedule          string          `json:"schedule,omitempty"`
	StartedAt         time.Time       `json:"started_at"`
	CompletedAt       time.Time       `json:"completed_at,omitempty"`
	SizeBytes         int64           `json:"size_bytes,omitempty"`
	Checksum          string          `json:"checksum,omitempty"` // "sha256:<hex>" of the artifact
	PostgresVersion   string          `json:"postgres_version,omitempty"`
	ClusterIdentifier string          `json:"cluster_identifier,omitempty"`
	Timeline          string          `json:"timeline,omitempty"`
	StartLSN          string          `json:"start_lsn,omitempty"`
	EndLSN            string          `json:"end_lsn,omitempty"`
	Contents          []string        `json:"contents,omitempty"` // physical: tar members; logical: detected dump type
	Storage           StorageLocator  `json:"storage"`
	WALStorage        *StorageLocator `json:"wal_storage,omitempty"`
	Error             string          `json:"error,omitempty"`
}

// Validate performs pure, offline metadata validation of a manifest: it confirms
// the record describes a usable, completed backup before a restore is allowed to
// trust it. It does not touch the artifact or storage. It returns a descriptive
// error naming the first problem found, or nil when the metadata is sound.
func (m *Manifest) Validate() error {
	if m == nil {
		return fmt.Errorf("backup manifest is missing")
	}
	if m.ID == "" {
		return fmt.Errorf("backup manifest has no ID")
	}
	if m.Database == "" {
		return fmt.Errorf("backup %q records no source database", m.ID)
	}
	if m.Type != TypeLogical && m.Type != TypePhysical {
		return fmt.Errorf("backup %q has an unknown type %q (expected physical or logical)", m.ID, m.Type)
	}
	switch m.Status {
	case StatusCompleted:
		// ok
	case StatusIncomplete:
		return fmt.Errorf("backup %q is incomplete (its run was interrupted) and cannot be used", m.ID)
	case StatusFailed:
		return fmt.Errorf("backup %q failed and cannot be used", m.ID)
	case StatusPending, StatusRunning:
		return fmt.Errorf("backup %q has not finished (status %s)", m.ID, m.Status)
	default:
		return fmt.Errorf("backup %q has an unknown status %q", m.ID, m.Status)
	}
	if m.Storage.Artifact == "" {
		return fmt.Errorf("backup %q records no stored artifact", m.ID)
	}
	if m.Checksum == "" {
		return fmt.Errorf("backup %q has no recorded checksum; its integrity cannot be verified", m.ID)
	}
	return nil
}

type Schedule struct {
	Name      string          `json:"name"`
	Database  string          `json:"database"`
	Type      string          `json:"type"`
	Interval  time.Duration   `json:"interval"`
	Storage   *StorageLocator `json:"storage,omitempty"`
	Path      string          `json:"path,omitempty"`
	Enabled   bool            `json:"enabled"`
	CreatedAt time.Time       `json:"created_at"`
	LastRunAt time.Time       `json:"last_run_at,omitempty"`
	NextRunAt time.Time       `json:"next_run_at"`
	LastError string          `json:"last_error,omitempty"`
}

type WALConfig struct {
	Database  string         `json:"database"`
	Storage   StorageLocator `json:"storage"`
	EnabledAt time.Time      `json:"enabled_at"`
}

type store struct {
	Version   string                `json:"version"`
	Backups   map[string]*Manifest  `json:"backups"`
	Schedules map[string]*Schedule  `json:"schedules"`
	WAL       map[string]*WALConfig `json:"wal"`
}

type Manager struct {
	config *config.Manager
	data   store
	mu     sync.RWMutex
}

func NewManager() (*Manager, error) {
	c, err := config.NewManagerWithPath("./storage/configs", "catalog.json")
	if err != nil {
		return nil, err
	}
	m := &Manager{config: c, data: store{Version: "2.0.0", Backups: map[string]*Manifest{}, Schedules: map[string]*Schedule{}, WAL: map[string]*WALConfig{}}}
	if c.Exists() {
		if err := c.Load(&m.data); err != nil {
			return nil, fmt.Errorf("load backup catalog: %w", err)
		}
	}
	m.ensureMaps()
	return m, nil
}

func (m *Manager) ensureMaps() {
	if m.data.Backups == nil {
		m.data.Backups = map[string]*Manifest{}
	}
	if m.data.Schedules == nil {
		m.data.Schedules = map[string]*Schedule{}
	}
	if m.data.WAL == nil {
		m.data.WAL = map[string]*WALConfig{}
	}
}

func (m *Manager) saveLocked() error { return m.config.Save(&m.data) }

func (m *Manager) PutBackup(manifest *Manifest) error {
	if manifest == nil || manifest.ID == "" {
		return fmt.Errorf("backup manifest ID is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data.Backups[manifest.ID] = manifest
	return m.saveLocked()
}

// ReconcileRunning quarantines interrupted backups. A backup left in pending or
// running with no completion time, whose start is older than grace, is assumed to
// have been interrupted (the process died before writing a terminal status) and is
// flipped to incomplete so it can never be mistaken for a valid recovery point. It
// returns the number of records changed.
func (m *Manager) ReconcileRunning(grace time.Duration) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cutoff := time.Now().Add(-grace)
	changed := 0
	for _, b := range m.data.Backups {
		if b.Status != StatusPending && b.Status != StatusRunning {
			continue
		}
		if !b.CompletedAt.IsZero() {
			continue
		}
		if b.StartedAt.After(cutoff) {
			continue
		}
		prior := b.Status
		b.Status = StatusIncomplete
		b.CompletedAt = time.Now().UTC()
		if b.Error == "" {
			b.Error = fmt.Sprintf("backup was still %s after %s; marked incomplete (the run was interrupted)", prior, grace)
		}
		changed++
	}
	if changed > 0 {
		if err := m.saveLocked(); err != nil {
			return 0, err
		}
	}
	return changed, nil
}

func (m *Manager) GetBackup(id string) (*Manifest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.data.Backups[id]
	if !ok {
		return nil, fmt.Errorf("backup '%s' not found", id)
	}
	copy := *v
	return &copy, nil
}

func (m *Manager) ListBackups(database, backupType, status, storage string, limit int) []*Manifest {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]*Manifest, 0)
	for _, v := range m.data.Backups {
		if (database != "" && v.Database != database) || (backupType != "" && v.Type != backupType) || (status != "" && v.Status != status) || (storage != "" && v.Storage.Profile != storage) {
			continue
		}
		copy := *v
		result = append(result, &copy)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].StartedAt.After(result[j].StartedAt) })
	if limit > 0 && len(result) > limit {
		result = result[:limit]
	}
	return result
}

func (m *Manager) PutSchedule(s *Schedule) error {
	if s == nil || s.Name == "" {
		return fmt.Errorf("schedule name is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.data.Schedules[s.Name]; exists {
		return fmt.Errorf("schedule '%s' already exists", s.Name)
	}
	m.data.Schedules[s.Name] = s
	return m.saveLocked()
}

func (m *Manager) GetSchedule(name string) (*Schedule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.data.Schedules[name]
	if !ok {
		return nil, fmt.Errorf("schedule '%s' not found", name)
	}
	copy := *v
	return &copy, nil
}

func (m *Manager) UpdateSchedule(s *Schedule) error {
	if s == nil || s.Name == "" {
		return fmt.Errorf("schedule name is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.data.Schedules[s.Name]; !ok {
		return fmt.Errorf("schedule '%s' not found", s.Name)
	}
	m.data.Schedules[s.Name] = s
	return m.saveLocked()
}

func (m *Manager) ListSchedules(database, status string) []*Schedule {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]*Schedule, 0)
	for _, v := range m.data.Schedules {
		if database != "" && v.Database != database {
			continue
		}
		if status != "" && ((status == "enabled") != v.Enabled) {
			continue
		}
		copy := *v
		result = append(result, &copy)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}

func (m *Manager) GetWAL(database string) (*WALConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.data.WAL[database]
	if !ok {
		return nil, os.ErrNotExist
	}
	copy := *v
	return &copy, nil
}

func (m *Manager) PutWAL(v *WALConfig) error {
	if v == nil || v.Database == "" {
		return fmt.Errorf("WAL database is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data.WAL[v.Database] = v
	return m.saveLocked()
}
