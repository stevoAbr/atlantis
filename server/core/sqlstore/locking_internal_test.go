// Copyright 2026 The Atlantis Authors
// SPDX-License-Identifier: Apache-2.0

package sqlstore

import (
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/runatlantis/atlantis/server/events/command"
	"github.com/runatlantis/atlantis/server/events/models"
	. "github.com/runatlantis/atlantis/testing"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestRowLockOmittedBySQLite(t *testing.T) {
	statement := lockStatement(t, false)
	Assert(t, !strings.Contains(statement, "FOR UPDATE"), "sqlite received a row lock clause: %s", statement)
}

// A dialector without the SQLite FOR override must receive the lock clause.
func TestRowLockRequestedWhereSupported(t *testing.T) {
	statement := lockStatement(t, true)
	Assert(t, strings.Contains(statement, "FOR UPDATE"), "row lock clause missing: %s", statement)
}

func lockStatement(t *testing.T, rowLocking bool) string {
	orm, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DryRun: true, Logger: logger.Default.LogMode(logger.Silent)})
	Ok(t, err)
	if rowLocking {
		delete(orm.ClauseBuilders, "FOR")
	}
	var statement string
	Ok(t, orm.Callback().Query().After("gorm:query").Register("capture", func(tx *gorm.DB) { statement = tx.Statement.SQL.String() }))
	_, err = lockPull(orm, "pull")
	Ok(t, err)
	Assert(t, statement != "", "no query captured")
	return statement
}

func TestUnlockExpiredLocks_SkipsLockRefreshedBeforePullGuard(t *testing.T) {
	s, err := OpenServer(t.TempDir())
	Ok(t, err)
	t.Cleanup(func() { Ok(t, s.Close()) })

	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	now := base.Add(2 * time.Hour)
	s.SetClock(func() time.Time { return now })

	repo := models.Repo{
		FullName:          "owner/repo",
		Owner:             "owner",
		Name:              "repo",
		CloneURL:          "https://github.com/owner/repo.git",
		SanitizedCloneURL: "https://github.com/owner/repo.git",
		VCSHost:           models.VCSHost{Type: models.Github, Hostname: "github.com"},
	}

	// Lock 1 (PR 42): expired at base+1h, will be "concurrently refreshed" right when lockPull runs.
	lock1 := models.ProjectLock{
		Project:   models.NewProject(repo.FullName, "env/prod", "prod"),
		Workspace: "default",
		Pull:      models.PullRequest{Num: 42, HeadCommit: "sha1", BaseRepo: repo},
		User:      models.User{Username: "alice"},
		Time:      base,
		ExpiresAt: base.Add(1 * time.Hour),
	}
	acquired, _, err := s.TryLock(lock1)
	Ok(t, err)
	Assert(t, acquired, "expected lock1 acquired")
	_, err = s.UpdatePullWithResults(lock1.Pull, []command.ProjectResult{{
		RepoRelDir:  "env/prod",
		ProjectName: "prod",
		Workspace:   "default",
		Command:     command.Plan,
		PlanSuccess: &models.PlanSuccess{},
	}})
	Ok(t, err)

	// Lock 2 (PR 43): also expired at base+1h, stays expired and must still be reaped in the same batch.
	lock2 := models.ProjectLock{
		Project:   models.NewProject(repo.FullName, "env/dev", "dev"),
		Workspace: "default",
		Pull:      models.PullRequest{Num: 43, HeadCommit: "sha2", BaseRepo: repo},
		User:      models.User{Username: "bob"},
		Time:      base,
		ExpiresAt: base.Add(1 * time.Hour),
	}
	acquired, _, err = s.TryLock(lock2)
	Ok(t, err)
	Assert(t, acquired, "expected lock2 acquired")
	_, err = s.UpdatePullWithResults(lock2.Pull, []command.ProjectResult{{
		RepoRelDir:  "env/dev",
		ProjectName: "dev",
		Workspace:   "default",
		Command:     command.Plan,
		PlanSuccess: &models.PlanSuccess{},
	}})
	Ok(t, err)

	// Simulate PostgreSQL READ COMMITTED interleaving: a concurrent TryLock commits
	// a refreshed expires_at for PR 42 after candidate discovery and before lockPull
	// completes, so the post-lock re-query observes the new future expires_at.
	refreshedExpiresAt := databaseTime(now.Add(1 * time.Hour))
	var pull1ID string
	Ok(t, s.db.Model(&pull{}).Where("number = ?", 42).Pluck("id", &pull1ID).Error)
	refreshed := false
	const cbName = "test:simulate_concurrent_refresh_on_lock_pull"
	Ok(t, s.db.Callback().Query().After("gorm:query").Register(cbName, func(tx *gorm.DB) {
		if refreshed || tx.Statement.Table != "pulls" {
			return
		}
		refreshed = true
		if err := tx.Session(&gorm.Session{NewDB: true}).
			Model(&lock{}).
			Where("pull_id = ?", pull1ID).
			Update("expires_at", &refreshedExpiresAt).Error; err != nil {
			_ = tx.AddError(err)
		}
	}))
	t.Cleanup(func() { _ = s.db.Callback().Query().Remove(cbName) })

	reaped, err := s.UnlockExpiredLocks(now)
	Ok(t, err)
	Assert(t, refreshed, "expected simulated concurrent refresh callback to fire")
	Equals(t, 1, len(reaped))
	Equals(t, 43, reaped[0].Pull.Num)

	// PR 42's refreshed lock and PlannedPlanStatus must remain intact.
	got1, err := s.GetLockInRepo(repo, lock1.Project, lock1.Workspace)
	Ok(t, err)
	Assert(t, got1 != nil, "refreshed lock must not be deleted")
	Assert(t, got1.ExpiresAt.Equal(refreshedExpiresAt), "expected refreshed ExpiresAt")
	status1, err := s.GetPullStatus(lock1.Pull)
	Ok(t, err)
	Equals(t, models.PlannedPlanStatus, status1.Projects[0].Status)

	// PR 43's expired lock must be deleted and marked DiscardedPlanStatus.
	got2, err := s.GetLockInRepo(repo, lock2.Project, lock2.Workspace)
	Ok(t, err)
	Assert(t, got2 == nil, "expired lock in same batch must be deleted")
	status2, err := s.GetPullStatus(lock2.Pull)
	Ok(t, err)
	Equals(t, models.DiscardedPlanStatus, status2.Projects[0].Status)
}

func TestUnlockIfExpired_SkipsLockRefreshedBeforeConditionalDelete(t *testing.T) {
	s, err := OpenServer(t.TempDir())
	Ok(t, err)
	t.Cleanup(func() { Ok(t, s.Close()) })

	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	now := base.Add(2 * time.Hour)
	s.SetClock(func() time.Time { return now })

	repo := models.Repo{
		FullName:          "owner/repo",
		Owner:             "owner",
		Name:              "repo",
		CloneURL:          "https://github.com/owner/repo.git",
		SanitizedCloneURL: "https://github.com/owner/repo.git",
		VCSHost:           models.VCSHost{Type: models.Github, Hostname: "github.com"},
	}
	want := models.ProjectLock{
		Project:   models.NewProject(repo.FullName, "env/prod", "prod"),
		Workspace: "default",
		Pull:      models.PullRequest{Num: 42, HeadCommit: "sha1", BaseRepo: repo},
		User:      models.User{Username: "alice"},
		Time:      base,
		ExpiresAt: base.Add(1 * time.Hour),
	}
	acquired, _, err := s.TryLock(want)
	Ok(t, err)
	Assert(t, acquired, "expected lock acquired")
	_, err = s.UpdatePullWithResults(want.Pull, []command.ProjectResult{{
		RepoRelDir:  "env/prod",
		ProjectName: "prod",
		Workspace:   "default",
		Command:     command.Plan,
		PlanSuccess: &models.PlanSuccess{},
	}})
	Ok(t, err)

	// Simulate expires_at being refreshed immediately before the conditional DELETE executes.
	refreshedExpiresAt := databaseTime(now.Add(1 * time.Hour))
	var pullID string
	Ok(t, s.db.Model(&pull{}).Where("number = ?", 42).Pluck("id", &pullID).Error)
	refreshed := false
	const cbName = "test:simulate_concurrent_refresh_before_delete"
	Ok(t, s.db.Callback().Delete().Before("gorm:delete").Register(cbName, func(tx *gorm.DB) {
		if refreshed || tx.Statement.Table != "locks" {
			return
		}
		refreshed = true
		if err := tx.Session(&gorm.Session{NewDB: true}).
			Model(&lock{}).
			Where("pull_id = ?", pullID).
			Update("expires_at", &refreshedExpiresAt).Error; err != nil {
			_ = tx.AddError(err)
		}
	}))
	t.Cleanup(func() { _ = s.db.Callback().Delete().Remove(cbName) })

	popped, err := s.UnlockIfExpired(repo, want.Project, want.Workspace, now)
	Ok(t, err)
	Assert(t, refreshed, "expected simulated refresh before delete to fire")
	Assert(t, popped == nil, "UnlockIfExpired must return nil when conditional DELETE affects 0 rows")

	got, err := s.GetLockInRepo(repo, want.Project, want.Workspace)
	Ok(t, err)
	Assert(t, got != nil, "refreshed lock must remain present")
	Assert(t, got.ExpiresAt.Equal(refreshedExpiresAt), "expected refreshed ExpiresAt")
	status, err := s.GetPullStatus(want.Pull)
	Ok(t, err)
	Equals(t, models.PlannedPlanStatus, status.Projects[0].Status)
}
