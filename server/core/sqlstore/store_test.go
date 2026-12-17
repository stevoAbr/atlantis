// Copyright 2026 The Atlantis Authors
// SPDX-License-Identifier: Apache-2.0

package sqlstore_test

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/runatlantis/atlantis/server/core/locking"
	"github.com/runatlantis/atlantis/server/core/sqlstore"
	"github.com/runatlantis/atlantis/server/events/command"
	"github.com/runatlantis/atlantis/server/events/models"
	. "github.com/runatlantis/atlantis/testing"
)

func openStore(t *testing.T, dir string) *sqlstore.Store {
	t.Helper()
	s, err := sqlstore.OpenServer(dir)
	Ok(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func fixture() models.ProjectLock {
	repo := models.Repo{FullName: "team/infra", Owner: "team", Name: "infra", CloneURL: "https://user:secret@git.example/team/infra.git", VCSHost: models.VCSHost{Hostname: "git.example", Type: models.Gitlab}}
	return models.ProjectLock{Project: models.NewProject(repo.FullName, "env/prod", "network"), Workspace: "production",
		Pull: models.PullRequest{BaseRepo: repo, Num: 42, HeadCommit: "first", BaseBranch: "main", Author: "alice"}, User: models.User{Username: "alice", Teams: []string{"ops"}}, Time: time.Now().Truncate(time.Second)}
}

func result(name string) command.ProjectResult {
	return command.ProjectResult{RepoRelDir: "env/prod", ProjectName: name, Workspace: "production", PlanSuccess: &models.PlanSuccess{}}
}

func TestDurabilityAndOwnership(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	want := fixture()
	ok, _, err := s.TryLock(want)
	Ok(t, err)
	Assert(t, ok, "lock not acquired")
	_, err = s.UpdatePullWithResults(want.Pull, []command.ProjectResult{result("network"), result("app")})
	Ok(t, err)
	_, err = s.LockCommand(command.Apply, want.Time)
	Ok(t, err)
	Ok(t, s.Close())
	s = openStore(t, dir)
	Ok(t, s.Ping())
	got, err := s.GetLockInRepo(want.Pull.BaseRepo, want.Project, want.Workspace)
	Ok(t, err)
	Equals(t, publicLock(want), *got)
	global, err := s.CheckCommandLock(command.Apply)
	Ok(t, err)
	Equals(t, want.Time.Unix(), global.LockMetadata.UnixTime)
	_, err = s.LockCommand(command.Apply, time.Now())
	Assert(t, err != nil, "duplicate global lock accepted")
	Ok(t, s.UnlockCommand(command.Apply))
	Assert(t, s.UnlockCommand(command.Apply) != nil, "missing global lock accepted")
	deleted, err := s.UnlockInRepoIfOwnedByPull(want.Pull.BaseRepo, want.Project, want.Workspace, 43)
	Ok(t, err)
	Assert(t, deleted == nil, "another PR unlocked the project")
	Ok(t, s.UpdateProjectStatus(want.Pull, want.Workspace, want.Project.Path, models.DiscardedPlanStatus))
	status, err := s.GetPullStatus(want.Pull)
	Ok(t, err)
	Equals(t, models.DiscardedPlanStatus, status.Projects[0].Status)
	Assert(t, status.Projects[1].Status != models.DiscardedPlanStatus, "status update changed more than the first matching project")
	Ok(t, s.DeletePullStatus(want.Pull))
	got, err = s.GetLockInRepo(want.Pull.BaseRepo, want.Project, want.Workspace)
	Ok(t, err)
	Assert(t, got != nil, "deleting status removed a lock")
	deleted, err = s.UnlockInRepoIfOwnedByPull(want.Pull.BaseRepo, want.Project, want.Workspace, 42)
	Ok(t, err)
	Assert(t, deleted != nil, "owner could not unlock")
	want.Pull.Num = 43
	ok, _, err = s.TryLock(want)
	Ok(t, err)
	Assert(t, ok, "next owner could not acquire")
	deleted, err = s.UnlockInRepoIfOwnedByPull(want.Pull.BaseRepo, want.Project, want.Workspace, 42)
	Ok(t, err)
	Assert(t, deleted == nil, "stale owner removed successor's lock")
}

func TestInstanceIsolationAndLockKeys(t *testing.T) {
	s := openStore(t, t.TempDir())
	client := locking.NewClient(s)
	urls := []string{"https://git.example/team/infra.git", "https://other.example/team/infra.git", "https://git.example:8443/team/infra.git", "https://git.example/gitlab/team/infra.git"}
	keys := map[string]bool{}
	for _, u := range urls {
		want := fixture()
		want.Pull.BaseRepo.CloneURL = u
		lock, err := client.TryLock(want.Project, want.Workspace, want.Pull, want.User)
		Ok(t, err)
		Assert(t, lock.LockAcquired, "instance collision for %s", u)
		Assert(t, !keys[lock.LockKey], "duplicate key")
		keys[lock.LockKey] = true
		Assert(t, !strings.Contains(lock.LockKey, "secret"), "credentials in key")
		got, err := client.GetLock(lock.LockKey)
		Ok(t, err)
		Equals(t, u, got.Pull.BaseRepo.CloneURL)
		_, err = s.UpdatePullWithResults(want.Pull, []command.ProjectResult{result("network")})
		Ok(t, err)
	}
	locks, err := client.List()
	Ok(t, err)
	Equals(t, 4, len(locks))
	want := fixture()
	deleted, err := client.UnlockByPull(want.Pull.BaseRepo, want.Pull.Num)
	Ok(t, err)
	Equals(t, 1, len(deleted))
	for key := range locks {
		lock, _ := client.GetLock(key)
		if lock == nil {
			continue
		}
		_, err := client.Unlock(key)
		Ok(t, err)
	}
	locks, err = client.List()
	Ok(t, err)
	Equals(t, 0, len(locks))
	for _, u := range urls {
		want.Pull.BaseRepo.CloneURL = u
		status, err := s.GetPullStatus(want.Pull)
		Ok(t, err)
		Assert(t, status != nil, "another instance lost status")
	}
	_, err = client.GetLock("team/infra/env/prod/production/network")
	Assert(t, err != nil, "legacy key accepted by scoped store")
}

func TestConcurrentLocksAndStatus(t *testing.T) {
	dir := t.TempDir()
	store := openStore(t, dir)
	var wg sync.WaitGroup
	winners := make(chan int, 16)
	errors := make(chan error, 32)
	for i := range 16 {
		wg.Go(func() {
			want := fixture()
			want.Pull.Num = i + 1
			ok, _, err := store.TryLock(want)
			if err != nil {
				errors <- err
			} else if ok {
				winners <- i
			}
		})
	}
	wg.Wait()
	close(winners)
	Equals(t, 1, len(winners))
	statusPull := fixture().Pull
	for i := range 16 {
		wg.Go(func() {
			_, err := store.UpdatePullWithResults(statusPull, []command.ProjectResult{result(fmt.Sprintf("project-%d", i))})
			if err != nil {
				errors <- err
			}
		})
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		Ok(t, err)
	}
	status, err := store.GetPullStatus(fixture().Pull)
	Ok(t, err)
	Equals(t, 16, len(status.Projects))
}

func TestCutoverRequiresFreshState(t *testing.T) {
	for _, name := range []string{"atlantis.db", "repos", "old-state"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			Ok(t, os.WriteFile(filepath.Join(dir, name), nil, 0600))
			_, err := sqlstore.OpenServer(dir)
			Assert(t, err != nil, "accepted legacy state")
			_, err = os.Stat(filepath.Join(dir, "atlantis.sqlite"))
			Assert(t, os.IsNotExist(err), "created database before rejecting cutover")
		})
	}
}

func TestSQLiteServerOwnership(t *testing.T) {
	dir := t.TempDir()
	first, err := sqlstore.OpenServer(dir)
	Ok(t, err)
	_, err = sqlstore.OpenServer(dir)
	Assert(t, err != nil, "second server acquired SQLite")
	Ok(t, first.Close())
	second, err := sqlstore.OpenServer(dir)
	Ok(t, err)
	Ok(t, second.Close())
}

func TestPlanHashPersistsAndTracksApplicablePlan(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	pull := fixture().Pull
	planned := result("network")
	planned.Command = command.Plan
	planned.PlanSuccess.PlanHash = strings.Repeat("a", 64)
	_, err := s.UpdatePullWithResults(pull, []command.ProjectResult{planned})
	Ok(t, err)
	Ok(t, s.Close())
	s = openStore(t, dir)
	check := func(want string) {
		t.Helper()
		status, err := s.GetPullStatus(pull)
		Ok(t, err)
		Equals(t, want, status.Projects[0].PlanHash)
	}
	check(planned.PlanSuccess.PlanHash)
	policy := planned
	policy.Command, policy.PlanSuccess = command.PolicyCheck, nil
	policy.PolicyCheckResults = &models.PolicyCheckResults{}
	_, err = s.UpdatePullWithResults(pull, []command.ProjectResult{policy})
	Ok(t, err)
	check(planned.PlanSuccess.PlanHash)
	apply := planned
	apply.Command, apply.PlanSuccess = command.Apply, nil
	apply.Error = errors.New("apply interrupted")
	_, err = s.UpdatePullWithResults(pull, []command.ProjectResult{apply})
	Ok(t, err)
	check(planned.PlanSuccess.PlanHash)
	apply.Error, apply.ApplySuccess = nil, "applied"
	_, err = s.UpdatePullWithResults(pull, []command.ProjectResult{apply})
	Ok(t, err)
	check("")
	_, err = s.UpdatePullWithResults(pull, []command.ProjectResult{planned})
	Ok(t, err)
	check(planned.PlanSuccess.PlanHash)
	pull.HeadCommit = "new-revision"
	_, err = s.UpdatePullWithResults(pull, []command.ProjectResult{policy})
	Ok(t, err)
	check("")
}

func publicLock(lock models.ProjectLock) models.ProjectLock {
	u, _ := url.Parse(lock.Pull.BaseRepo.CloneURL)
	u.User = nil
	lock.Pull.BaseRepo.CloneURL = u.String()
	lock.Pull.BaseRepo.SanitizedCloneURL = u.String()
	return lock
}

func TestLockExpiry_PersistenceRefreshFilteringAndAtomicDiscard(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)

	base := time.Date(2026, 6, 1, 12, 0, 0, 500000000, time.UTC)
	now := base
	s.SetClock(func() time.Time { return now })

	// Global command lock should never be affected by UnlockExpiredLocks.
	_, err := s.LockCommand(command.Apply, base)
	Ok(t, err)

	// Acquire lock with 1h TTL and record a planned project status.
	want := fixture()
	want.Time = base
	want.ExpiresAt = base.Add(1 * time.Hour)
	acquired, _, err := s.TryLock(want)
	Ok(t, err)
	Assert(t, acquired, "expected lock to be acquired")

	planned := result("network")
	planned.Command = command.Plan
	_, err = s.UpdatePullWithResults(want.Pull, []command.ProjectResult{planned})
	Ok(t, err)

	// Reopen database to verify ExpiresAt persists across restart (migration 00002_lock_expiry.sql).
	Ok(t, s.Close())
	s = openStore(t, dir)
	s.SetClock(func() time.Time { return now })

	got, err := s.GetLockInRepo(want.Pull.BaseRepo, want.Project, want.Workspace)
	Ok(t, err)
	Assert(t, got != nil, "expected persisted lock")
	Assert(t, got.ExpiresAt.Equal(want.ExpiresAt), "expected persisted ExpiresAt %v, got %v", want.ExpiresAt, got.ExpiresAt)

	// Lock without TTL on another project.
	noTTL := fixture()
	noTTL.Project = models.NewProject(noTTL.Pull.BaseRepo.FullName, "env/staging", "app")
	noTTL.Pull.Num = 43
	noTTL.Time = base
	noTTL.ExpiresAt = time.Time{}
	acquired, _, err = s.TryLock(noTTL)
	Ok(t, err)
	Assert(t, acquired, "expected no-TTL lock to be acquired")

	// Same PR re-plan refreshes revision, user, teams, created_at, and expires_at.
	now = base.Add(30 * time.Minute)
	refreshed := want
	refreshed.Time = now
	refreshed.ExpiresAt = now.Add(1 * time.Hour)
	refreshed.Pull.HeadCommit = "second-commit"
	refreshed.User = models.User{Username: "alice-replan", Teams: []string{"ops", "sre"}}
	acquired, _, err = s.TryLock(refreshed)
	Ok(t, err)
	Assert(t, acquired, "expected same PR refresh to succeed")

	got, err = s.GetLockInRepo(want.Pull.BaseRepo, want.Project, want.Workspace)
	Ok(t, err)
	Assert(t, got != nil, "expected refreshed lock")
	Equals(t, "second-commit", got.Pull.HeadCommit)
	Equals(t, "alice-replan", got.User.Username)
	Equals(t, []string{"ops", "sre"}, got.User.Teams)
	Assert(t, got.ExpiresAt.Equal(base.Add(90*time.Minute)), "expected refreshed ExpiresAt")

	// Different PR cannot overwrite non-expired lock.
	other := want
	other.Pull.Num = 99
	acquired, curr, err := s.TryLock(other)
	Ok(t, err)
	Equals(t, false, acquired)
	Equals(t, 42, curr.Pull.Num)

	// Before expiry (1 microsecond before), lock is still active and UnlockIfExpired returns nil.
	now = base.Add(90 * time.Minute).Add(-time.Microsecond)
	got, err = s.GetLockInRepo(want.Pull.BaseRepo, want.Project, want.Workspace)
	Ok(t, err)
	Assert(t, got != nil, "expected lock active 1us before expiry")

	popped, err := s.UnlockIfExpired(want.Pull.BaseRepo, want.Project, want.Workspace, now)
	Ok(t, err)
	Assert(t, popped == nil, "should not unlock before expiry")

	// At exact expiry boundary (expires_at == now), GetLockInRepo and List filter it out.
	now = base.Add(90 * time.Minute)
	got, err = s.GetLockInRepo(want.Pull.BaseRepo, want.Project, want.Workspace)
	Ok(t, err)
	Assert(t, got == nil, "expected GetLockInRepo to filter expired lock")

	listed, err := s.List()
	Ok(t, err)
	Equals(t, 1, len(listed))
	Equals(t, 43, listed[0].Pull.Num)

	// UnlockIfExpired atomically pops lock and marks project_statuses DiscardedPlanStatus.
	popped, err = s.UnlockIfExpired(want.Pull.BaseRepo, want.Project, want.Workspace, now)
	Ok(t, err)
	Assert(t, popped != nil, "expected UnlockIfExpired to return expired lock")
	Equals(t, 42, popped.Pull.Num)

	pullStatus, err := s.GetPullStatus(want.Pull)
	Ok(t, err)
	Equals(t, models.DiscardedPlanStatus, pullStatus.Projects[0].Status)

	// Second UnlockIfExpired returns nil.
	poppedAgain, err := s.UnlockIfExpired(want.Pull.BaseRepo, want.Project, want.Workspace, now)
	Ok(t, err)
	Assert(t, poppedAgain == nil, "expected second UnlockIfExpired to return nil")

	// Add another expired lock and active lock; UnlockExpiredLocks reaps only expired and marks status discarded.
	exp2 := fixture()
	exp2.Project = models.NewProject(exp2.Pull.BaseRepo.FullName, "env/dev", "dev")
	exp2.Pull.Num = 44
	exp2.Time = now.Add(-10 * time.Minute)
	exp2.ExpiresAt = now.Add(-1 * time.Second)
	acquired, _, err = s.TryLock(exp2)
	Ok(t, err)
	Assert(t, acquired, "expected exp2 acquired")
	_, err = s.UpdatePullWithResults(exp2.Pull, []command.ProjectResult{{RepoRelDir: "env/dev", ProjectName: "dev", Workspace: exp2.Workspace, Command: command.Plan, PlanSuccess: &models.PlanSuccess{}}})
	Ok(t, err)

	active := fixture()
	active.Project = models.NewProject(active.Pull.BaseRepo.FullName, "env/qa", "qa")
	active.Pull.Num = 45
	active.Time = now
	active.ExpiresAt = now.Add(15 * time.Minute)
	acquired, _, err = s.TryLock(active)
	Ok(t, err)
	Assert(t, acquired, "expected active acquired")

	reaped, err := s.UnlockExpiredLocks(now)
	Ok(t, err)
	Equals(t, 1, len(reaped))
	Equals(t, 44, reaped[0].Pull.Num)

	exp2Status, err := s.GetPullStatus(exp2.Pull)
	Ok(t, err)
	Equals(t, models.DiscardedPlanStatus, exp2Status.Projects[0].Status)

	// Remaining active + no-TTL locks stay intact, and global command lock stays intact.
	listed, err = s.List()
	Ok(t, err)
	Equals(t, 2, len(listed))

	cmdLock, err := s.CheckCommandLock(command.Apply)
	Ok(t, err)
	Assert(t, cmdLock != nil && cmdLock.IsLocked(), "global apply lock should be unaffected")

	// Refreshing from a TTL lock to a no-TTL lock clears expires_at to NULL.
	activeNoTTL := active
	activeNoTTL.ExpiresAt = time.Time{}
	acquired, _, err = s.TryLock(activeNoTTL)
	Ok(t, err)
	Assert(t, acquired, "expected refresh to no-TTL to succeed")
	got, err = s.GetLockInRepo(active.Pull.BaseRepo, active.Project, active.Workspace)
	Ok(t, err)
	Assert(t, got != nil && got.ExpiresAt.IsZero(), "expected ExpiresAt to be cleared to zero")
}

func TestLockExpiry_RefreshedLockNotDeletedByUnlockIfExpiredOrUnlockExpiredLocks(t *testing.T) {
	s := openStore(t, t.TempDir())

	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	now := base.Add(2 * time.Hour)
	s.SetClock(func() time.Time { return now })

	// Lock starts expired relative to now, with a planned status.
	want := fixture()
	want.Time = base
	want.ExpiresAt = base.Add(1 * time.Hour)
	acquired, _, err := s.TryLock(want)
	Ok(t, err)
	Assert(t, acquired, "expected initial lock acquired")

	planned := result("network")
	planned.Command = command.Plan
	_, err = s.UpdatePullWithResults(want.Pull, []command.ProjectResult{planned})
	Ok(t, err)

	// Same PR refreshes the lock before unlock runs.
	refreshed := want
	refreshed.Time = now
	refreshed.ExpiresAt = now.Add(1 * time.Hour)
	refreshed.Pull.HeadCommit = "refreshed-commit"
	acquired, _, err = s.TryLock(refreshed)
	Ok(t, err)
	Assert(t, acquired, "expected refresh to succeed")

	// Neither UnlockIfExpired nor UnlockExpiredLocks may delete the refreshed lock or discard its status.
	popped, err := s.UnlockIfExpired(want.Pull.BaseRepo, want.Project, want.Workspace, now)
	Ok(t, err)
	Assert(t, popped == nil, "UnlockIfExpired must not delete refreshed lock")

	reaped, err := s.UnlockExpiredLocks(now)
	Ok(t, err)
	Equals(t, 0, len(reaped))

	got, err := s.GetLockInRepo(want.Pull.BaseRepo, want.Project, want.Workspace)
	Ok(t, err)
	Assert(t, got != nil, "refreshed lock must remain active")
	Equals(t, "refreshed-commit", got.Pull.HeadCommit)

	pullStatus, err := s.GetPullStatus(want.Pull)
	Ok(t, err)
	Equals(t, models.PlannedPlanStatus, pullStatus.Projects[0].Status)

	// Concurrent TryLock refreshes racing with UnlockIfExpired and UnlockExpiredLocks
	// must never delete the refreshed lock or error.
	var wg sync.WaitGroup
	errs := make(chan error, 30)
	for i := range 10 {
		wg.Add(3)
		go func(step int) {
			defer wg.Done()
			next := refreshed
			next.ExpiresAt = now.Add(time.Duration(step+1) * time.Hour)
			ok, _, err := s.TryLock(next)
			if err != nil {
				errs <- err
			} else if !ok {
				errs <- errors.New("expected concurrent same-PR refresh to succeed")
			}
		}(i)
		go func() {
			defer wg.Done()
			popped, err := s.UnlockIfExpired(want.Pull.BaseRepo, want.Project, want.Workspace, now)
			if err != nil {
				errs <- err
			} else if popped != nil {
				errs <- errors.New("UnlockIfExpired unexpectedly deleted refreshed lock")
			}
		}()
		go func() {
			defer wg.Done()
			reaped, err := s.UnlockExpiredLocks(now)
			if err != nil {
				errs <- err
			} else if len(reaped) != 0 {
				errs <- errors.New("UnlockExpiredLocks unexpectedly deleted refreshed lock")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		Ok(t, err)
	}

	got, err = s.GetLockInRepo(want.Pull.BaseRepo, want.Project, want.Workspace)
	Ok(t, err)
	Assert(t, got != nil, "refreshed lock must survive concurrent expiry checks")
	pullStatus, err = s.GetPullStatus(want.Pull)
	Ok(t, err)
	Equals(t, models.PlannedPlanStatus, pullStatus.Projects[0].Status)
}
