package git

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
)

// BindAgent attaches an agent to projectRoot, automatically allocating an
// isolated git worktree when effective mode is "isolated" and projectRoot is a
// git repository (ADR-0004).
func (s *Service) BindAgent(ctx context.Context, a *agent.Agent, projectRoot, wtMode string) error {
	if !agent.ValidWorktreeMode(wtMode) {
		return fmt.Errorf("unknown worktree mode %q", wtMode)
	}
	projectRoot = strings.TrimSpace(projectRoot)
	cur := a.Spec()
	if projectRoot == "" {
		s.releaseCleanWorktree(ctx, cur.WorktreeID, a.ID())
		return a.SetWorktreeBinding("", "", "", "", wtMode)
	}
	cleanRoot, err := s.agents.ProjectDir(projectRoot)
	if err != nil {
		return err
	}
	eff := wtMode
	if eff == "" {
		if cur.LocalAgent != "" {
			eff = agent.WorktreeIsolated
		} else {
			eff = agent.WorktreeShared
		}
	}
	if eff == agent.WorktreeIsolated {
		if _, repoErr := s.Repo(ctx, cleanRoot); repoErr == nil {
			if cur.WorktreeID != "" && cur.ProjectRoot == cleanRoot {
				if w, ok := s.Worktree(cur.WorktreeID); ok && w.State == WTActive {
					if _, stErr := os.Stat(w.Path); stErr == nil {
						return a.SetWorktreeBinding(cleanRoot, w.Path, w.ID, w.Branch, wtMode)
					}
				}
			}
			s.releaseCleanWorktree(ctx, cur.WorktreeID, a.ID())
			w, spawnErr := s.Spawn(ctx, SpawnRequest{
				Dir:     cleanRoot,
				Holder:  a.ID(),
				Parent:  a.ID(),
				Session: cur.Session,
				Origin:  "person",
				Actor:   PersonActor(""),
			})
			if spawnErr == nil {
				return a.SetWorktreeBinding(cleanRoot, w.Path, w.ID, w.Branch, wtMode)
			}
			if s.c != nil {
				s.c.Log().Warn("git: could not spawn isolated worktree; falling back to project folder", "agent", a.ID(), "dir", cleanRoot, "err", spawnErr)
			}
			return a.SetWorktreeBinding(cleanRoot, cleanRoot, "", "", wtMode)
		}
	}
	s.releaseCleanWorktree(ctx, cur.WorktreeID, a.ID())
	return a.SetWorktreeBinding(cleanRoot, cleanRoot, "", "", wtMode)
}

func (s *Service) releaseCleanWorktree(ctx context.Context, wtID, agentID string) {
	if wtID == "" {
		return
	}
	w, ok := s.Worktree(wtID)
	if !ok || w.State != WTActive {
		return
	}
	dirty, ahead, err := s.hasWork(ctx, w)
	if err != nil || dirty || ahead > 0 {
		return
	}
	if _, hasRev := s.reviewOfBranch(w.Repo, w.Branch); hasRev {
		return
	}
	_, _ = s.Remove(ctx, RemoveRequest{ID: wtID, Actor: agentActor(agentID)})
}

func (s *Service) cleanupDeletedAgent(agentID string) {
	ctx := context.Background()
	for _, w := range s.Worktrees("", false) {
		if w.Holder == agentID && w.Parent == agentID {
			s.releaseCleanWorktree(ctx, w.ID, agentID)
		}
	}
}
