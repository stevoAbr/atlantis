// Copyright 2026 The Atlantis Authors
// SPDX-License-Identifier: Apache-2.0

package events

import (
	"fmt"
	"time"

	"github.com/runatlantis/atlantis/server/core/db"
	"github.com/runatlantis/atlantis/server/core/locking"
	"github.com/runatlantis/atlantis/server/core/planstore"
	"github.com/runatlantis/atlantis/server/events/models"
	"github.com/runatlantis/atlantis/server/events/vcs"
	"github.com/runatlantis/atlantis/server/logging"
)

// DefaultLockExpiryReaperPeriod is how frequently the background reaper scans
// for expired project locks.
const DefaultLockExpiryReaperPeriod = 1 * time.Minute

// LockExpiryHandler performs plan cleanup, status updates, and PR commenting
// when a project lock expires due to TTL timeout. It is shared between the
// background LockExpiryReaper and lazy takeover in DefaultProjectLocker.
type LockExpiryHandler struct {
	WorkingDir WorkingDir
	Database   db.Database
	PlanStore  planstore.PlanStore
	VCSClient  vcs.Client
	// Durable is true when backed by sqlstore, which already marks project_statuses
	// as DiscardedPlanStatus inside the atomic unlock transaction.
	Durable bool
}

// HandleExpiredLock cleans up artifacts for an expired lock and notifies the
// pull request that held it. Errors are logged and do not abort remaining
// cleanup steps.
func (h *LockExpiryHandler) HandleExpiredLock(logger logging.SimpleLogging, lock models.ProjectLock) {
	if h.WorkingDir != nil {
		if err := h.WorkingDir.DeletePlan(logger, lock.Pull.BaseRepo, lock.Pull, lock.Workspace, lock.Project.Path, lock.Project.ProjectName); err != nil {
			logger.Warn("deleting local plan for expired lock dir %q workspace %q failed %s", lock.Project.Path, lock.Workspace, err)
		}
	}

	if h.PlanStore != nil {
		if err := planstore.DeletePlanForProjectInRepo(h.PlanStore, lock.Pull.BaseRepo, lock.Pull.Num, lock.Workspace, lock.Project.Path, lock.Project.ProjectName); err != nil {
			logger.Warn("deleting external plan for expired lock dir %q workspace %q failed %s", lock.Project.Path, lock.Workspace, err)
		}
	}

	if lock.Pull.BaseRepo == (models.Repo{}) {
		logger.Debug("skipping status update and comment for expired lock because base repo is empty")
		return
	}

	if !h.Durable && h.Database != nil {
		if err := h.Database.UpdateProjectStatus(lock.Pull, lock.Workspace, lock.Project.Path, models.DiscardedPlanStatus); err != nil {
			logger.Err("updating project status for expired lock dir %q workspace %q failed %s", lock.Project.Path, lock.Workspace, err)
		}
	}

	if h.VCSClient != nil {
		comment := fmt.Sprintf("**Warning**: The plan for dir: `%s` workspace: `%s` was **discarded** because the lock expired due to timeout.\n\n"+
			"To `apply` this plan you must run `plan` again.", lock.Project.Path, lock.Workspace)
		if err := h.VCSClient.CreateComment(logger, lock.Pull.BaseRepo, lock.Pull.Num, comment, ""); err != nil {
			logger.Warn("commenting on pull request %d for expired lock failed %s", lock.Pull.Num, err)
		}
	}
}

// LockExpiryReaper implements scheduled.Job to periodically release expired
// project locks and clean up their saved plans.
type LockExpiryReaper struct {
	Locker  locking.Locker
	Handler *LockExpiryHandler
	Logger  logging.SimpleLogging
}

// Run unlocks all expired project locks and handles cleanup for each one.
func (r *LockExpiryReaper) Run() {
	expiredLocks, err := r.Locker.UnlockExpiredLocks()
	if err != nil {
		r.Logger.Err("unlocking expired locks failed %s", err)
		return
	}
	for _, lock := range expiredLocks {
		r.Logger.Info("lock expired for repo %q pull %d dir %q workspace %q", lock.Project.RepoFullName, lock.Pull.Num, lock.Project.Path, lock.Workspace)
		if r.Handler != nil {
			r.Handler.HandleExpiredLock(r.Logger, lock)
		}
	}
}
