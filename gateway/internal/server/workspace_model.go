package server

import (
	"context"

	"acpcode/gateway/internal/harness"
	"acpcode/gateway/internal/ompmodel"
)

// productivityState is the initialize flag "on" or "off": "on" when the config has the productivity
// block (productivity-setup-plan section 5).
func (s *Server) productivityState() string {
	if s.cfg.Productivity != nil {
		return "on"
	}
	return "off"
}

// installOmpModel copies the saved model settings into the home of an omp agent in the workspace,
// before the agent starts (productivity-setup-plan section 4). Other projects, and other harnesses,
// get nothing. Without saved settings it does nothing. It holds no lock and logs no path or content.
func (s *Server) installOmpModel(ctx context.Context, projectID, runner string) error {
	if s.cfg.Productivity == nil || s.harnessOfRunner(runner) != harness.Omp {
		return nil
	}
	ws, err := s.projectIsWorkspace(ctx, projectID)
	if err != nil || !ws {
		return err
	}
	_, err = ompmodel.Install(s.cfg.StateDir, s.projectHome(projectID))
	return err
}
