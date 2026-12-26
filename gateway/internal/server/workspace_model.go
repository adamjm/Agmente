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

// installOmpModel copies the saved model settings into the home of an omp agent before it starts
// (productivity-setup-plan section 4). In the workspace that is every omp runner, and the saved copy
// always wins. In an ordinary project it is the block's two omp runners only, and settings the
// project already has are kept (D-173). Other harnesses get nothing. Without saved settings it does
// nothing. It holds no lock and logs no path or content.
func (s *Server) installOmpModel(ctx context.Context, projectID, runner string) error {
	pc := s.cfg.Productivity
	if pc == nil || s.harnessOfRunner(runner) != harness.Omp {
		return nil
	}
	ws, err := s.projectIsWorkspace(ctx, projectID)
	if err != nil {
		return err
	}
	if ws {
		_, err = ompmodel.Install(s.cfg.StateDir, s.projectHome(projectID))
	} else if runner == pc.Runner || runner == pc.ShellRunner {
		_, err = ompmodel.InstallUnlessOwn(s.cfg.StateDir, s.projectHome(projectID))
	}
	return err
}
