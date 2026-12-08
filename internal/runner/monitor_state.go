package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
)

const monitorStateVersion = 1

type monitorState struct {
	Version  int           `json:"version"`
	LogURL   string        `json:"log_url"`
	Tiled    bool          `json:"tiled"`
	Position int64         `json:"position"`
	Gaps     []ctlog.Range `json:"gaps"`
}

func (s *monitorState) validate() error {
	if s.Version != monitorStateVersion {
		return fmt.Errorf("unsupported version %d", s.Version)
	}
	if s.Position < 0 {
		return fmt.Errorf("negative position %d", s.Position)
	}
	for _, g := range s.Gaps {
		if g.Start < 0 || g.Start >= g.End || g.End > s.Position {
			return fmt.Errorf("invalid gap [%d, %d) at position %d", g.Start, g.End, s.Position)
		}
	}
	return nil
}

func (r *Runner) monitorStatePath(logURL string) string {
	return filepath.Join(r.opts.StateDir, stateFileName(strings.TrimSuffix(logURL, "/"))+".monitor.json")
}

func (r *Runner) loadMonitorState(logURL string) (*monitorState, error) {
	path := r.monitorStatePath(logURL)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading monitor state: %w", err)
	}

	var s monitorState
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parsing monitor state %s: %w", path, err)
	}
	if err := s.validate(); err != nil {
		return nil, fmt.Errorf("monitor state %s: %w", path, err)
	}
	return &s, nil
}

func (r *Runner) saveMonitorState(s monitorState) error {
	s.Version = monitorStateVersion
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(r.opts.StateDir, 0o700); err != nil {
		return err
	}
	return writeFileAtomic(r.monitorStatePath(s.LogURL), data)
}
