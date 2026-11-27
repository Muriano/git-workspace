// Package state keeps the per-checkout repo selection inside the umbrella's git dir,
// so every umbrella worktree has its own and nothing is versioned.
package state

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/Muriano/git-workspace/internal/gitx"
)

// State is the per-checkout state.
type State struct {
	Selected []string `json:"selected"`
	Strategy string   `json:"strategy,omitempty"` // strategy used to materialize this worktree
}

func file(ctx context.Context, checkout string) (string, error) {
	gd, err := gitx.GitDir(ctx, checkout)
	if err != nil {
		return "", err
	}
	return filepath.Join(gd, "git-workspace", "state.json"), nil
}

// Load returns the state of checkout; a missing file yields an empty state.
func Load(ctx context.Context, checkout string) (*State, error) {
	f, err := file(ctx, checkout)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(f)
	if errors.Is(err, os.ErrNotExist) {
		return &State{}, nil
	}
	if err != nil {
		return nil, err
	}
	s := &State{}
	return s, json.Unmarshal(b, s)
}

// Save persists the state of checkout.
func (s *State) Save(ctx context.Context, checkout string) error {
	f, err := file(ctx, checkout)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(f, b, 0o644)
}

// Add selects names (idempotent, keeps order).
func (s *State) Add(names ...string) {
	for _, n := range names {
		if !slices.Contains(s.Selected, n) {
			s.Selected = append(s.Selected, n)
		}
	}
}

// Remove unselects names.
func (s *State) Remove(names ...string) {
	s.Selected = slices.DeleteFunc(s.Selected, func(n string) bool { return slices.Contains(names, n) })
}
