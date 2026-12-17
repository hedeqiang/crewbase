package git

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/vcs"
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
	// Keep the old checkout until the replacement is persisted. In
	// particular an unborn HEAD or a failed Git command must never turn
	// "isolated" into permission to write to the original checkout.
	bind := func(root, ws, id, branch string) error {
		if cur.ProjectRoot == root && cur.SharedWorkspace == ws && cur.WorktreeID == id && cur.WorktreeBranch == branch && cur.WorktreeMode == wtMode {
			return nil
		}
		if err := a.SetWorktreeBinding(root, ws, id, branch, wtMode); err != nil {
			return err
		}
		if cur.WorktreeID != id {
			s.releaseCleanWorktree(ctx, cur.WorktreeID, a.ID())
		}
		return nil
	}
	if projectRoot == "" {
		return bind("", "", "", "")
	}
	cleanRoot, err := s.agents.ProjectDir(projectRoot)
	if err != nil {
		return err
	}
	curMode := cur
	curMode.WorktreeMode = wtMode
	if curMode.EffectiveWorktreeMode() == agent.WorktreeIsolated {
		if cur.WorktreeID != "" && cur.ProjectRoot == cleanRoot {
			w, ok := s.Worktree(cur.WorktreeID)
			if !ok || w.State != WTActive || w.Holder != a.ID() {
				return errors.New("isolated worktree is no longer active")
			}
			real, err := filepath.EvalSymlinks(w.Path)
			if err != nil || real != w.Path || real == cleanRoot {
				return errors.New("isolated worktree is missing or redirected")
			}
			g, err := s.vcs()
			if err != nil {
				return err
			}
			info, err := g.Probe(ctx, w.Path)
			if err != nil || !info.Linked || info.Root != w.Path || info.ID != w.Repo {
				return errors.New("isolated worktree no longer matches its repository")
			}
			return bind(cleanRoot, w.Path, w.ID, w.Branch)
		}
		s.forget(cleanRoot)
		if _, err := s.Repo(ctx, cleanRoot); err != nil {
			if errors.Is(err, vcs.ErrNotRepo) {
				return bind(cleanRoot, cleanRoot, "", "")
			}
			return fmt.Errorf("probe project repository: %w", err)
		}
		w, spawnErr := s.Spawn(ctx, SpawnRequest{
			Dir:     cleanRoot,
			Holder:  a.ID(),
			Parent:  a.ID(),
			Session: cur.Session,
			Origin:  "person",
			Actor:   PersonActor(""),
		})
		if spawnErr != nil {
			return fmt.Errorf("create isolated worktree: %w", spawnErr)
		}
		if err := bind(cleanRoot, w.Path, w.ID, w.Branch); err != nil {
			s.releaseCleanWorktree(ctx, w.ID, a.ID())
			return err
		}
		return nil
	}
	return bind(cleanRoot, cleanRoot, "", "")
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
