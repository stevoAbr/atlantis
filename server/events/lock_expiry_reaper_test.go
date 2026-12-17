// Copyright 2026 The Atlantis Authors
// SPDX-License-Identifier: Apache-2.0

package events_test

import (
	"errors"
	"testing"
	"time"

	. "github.com/petergtz/pegomock/v4"
	"github.com/runatlantis/atlantis/server/core/boltdb"
	dbmocks "github.com/runatlantis/atlantis/server/core/db/mocks"
	"github.com/runatlantis/atlantis/server/core/locking"
	lockingmocks "github.com/runatlantis/atlantis/server/core/locking/mocks"
	"github.com/runatlantis/atlantis/server/core/planstore"
	"github.com/runatlantis/atlantis/server/events"
	eventmocks "github.com/runatlantis/atlantis/server/events/mocks"
	"github.com/runatlantis/atlantis/server/events/models"
	vcsmocks "github.com/runatlantis/atlantis/server/events/vcs/mocks"
	"github.com/runatlantis/atlantis/server/logging"
	. "github.com/runatlantis/atlantis/testing"
	"go.uber.org/mock/gomock"
)

type stubPlanStore struct {
	planstore.LocalPlanStore
	deletedKeys []string
	deleteErr   error
}

func (s *stubPlanStore) DeletePlanForProject(owner, repo string, _ int, workspace, repoRelDir, projectName string) error {
	s.deletedKeys = append(s.deletedKeys, owner+"/"+repo+"/"+workspace+"/"+repoRelDir+"/"+projectName)
	return s.deleteErr
}

var _ planstore.PlanStore = (*stubPlanStore)(nil)

func TestLockExpiryHandler_HandleExpiredLock_NonDurableWithPlanStore(t *testing.T) {
	RegisterMockTestingT(t)
	ctrl := gomock.NewController(t)
	mockDB := dbmocks.NewMockDatabase(ctrl)
	mockWorkingDir := eventmocks.NewMockWorkingDir()
	mockVCS := vcsmocks.NewMockClient()
	ps := &stubPlanStore{}

	baseRepo := models.Repo{FullName: "owner/repo", Owner: "owner", Name: "repo"}
	pull := models.PullRequest{Num: 7, BaseRepo: baseRepo}
	lock := models.ProjectLock{
		Project:   models.NewProject("owner/repo", "env/prod", "prod"),
		Pull:      pull,
		Workspace: "production",
	}

	mockDB.EXPECT().UpdateProjectStatus(pull, "production", "env/prod", models.DiscardedPlanStatus).Return(nil)

	handler := &events.LockExpiryHandler{
		WorkingDir: mockWorkingDir,
		Database:   mockDB,
		PlanStore:  ps,
		VCSClient:  mockVCS,
		Durable:    false,
	}

	logger := logging.NewNoopLogger(t)
	handler.HandleExpiredLock(logger, lock)

	mockWorkingDir.VerifyWasCalledOnce().DeletePlan(logger, baseRepo, pull, "production", "env/prod", "prod")
	Equals(t, 1, len(ps.deletedKeys))
	expComment := "**Warning**: The plan for dir: `env/prod` workspace: `production` was **discarded** because the lock expired due to timeout.\n\nTo `apply` this plan you must run `plan` again."
	mockVCS.VerifyWasCalledOnce().CreateComment(logger, baseRepo, 7, expComment, "")
}

func TestLockExpiryHandler_HandleExpiredLock_DurableSkipsStatusUpdate(t *testing.T) {
	RegisterMockTestingT(t)
	ctrl := gomock.NewController(t)
	mockDB := dbmocks.NewMockDatabase(ctrl)
	mockWorkingDir := eventmocks.NewMockWorkingDir()
	mockVCS := vcsmocks.NewMockClient()

	baseRepo := models.Repo{FullName: "owner/repo"}
	pull := models.PullRequest{Num: 8, BaseRepo: baseRepo}
	lock := models.ProjectLock{
		Project:   models.NewProject("owner/repo", "env/dev", ""),
		Pull:      pull,
		Workspace: "default",
	}

	// No UpdateProjectStatus expectation on mockDB because Durable == true.
	handler := &events.LockExpiryHandler{
		WorkingDir: mockWorkingDir,
		Database:   mockDB,
		VCSClient:  mockVCS,
		Durable:    true,
	}

	logger := logging.NewNoopLogger(t)
	handler.HandleExpiredLock(logger, lock)

	mockWorkingDir.VerifyWasCalledOnce().DeletePlan(logger, baseRepo, pull, "default", "env/dev", "")
	expComment := "**Warning**: The plan for dir: `env/dev` workspace: `default` was **discarded** because the lock expired due to timeout.\n\nTo `apply` this plan you must run `plan` again."
	mockVCS.VerifyWasCalledOnce().CreateComment(logger, baseRepo, 8, expComment, "")
}

func TestLockExpiryHandler_HandleExpiredLock_ContinuesOnDeletePlanErrors(t *testing.T) {
	RegisterMockTestingT(t)
	ctrl := gomock.NewController(t)
	mockDB := dbmocks.NewMockDatabase(ctrl)
	mockWorkingDir := eventmocks.NewMockWorkingDir()
	mockVCS := vcsmocks.NewMockClient()
	ps := &stubPlanStore{deleteErr: errors.New("s3 error")}

	baseRepo := models.Repo{FullName: "owner/repo"}
	pull := models.PullRequest{Num: 9, BaseRepo: baseRepo}
	lock := models.ProjectLock{
		Project:   models.NewProject("owner/repo", "dir", ""),
		Pull:      pull,
		Workspace: "default",
	}

	When(mockWorkingDir.DeletePlan(Any[logging.SimpleLogging](), Any[models.Repo](), Any[models.PullRequest](), AnyString(), AnyString(), AnyString())).
		ThenReturn(errors.New("local delete error"))
	mockDB.EXPECT().UpdateProjectStatus(pull, "default", "dir", models.DiscardedPlanStatus).Return(nil)

	handler := &events.LockExpiryHandler{
		WorkingDir: mockWorkingDir,
		Database:   mockDB,
		PlanStore:  ps,
		VCSClient:  mockVCS,
	}

	logger := logging.NewNoopLogger(t)
	handler.HandleExpiredLock(logger, lock)

	expComment := "**Warning**: The plan for dir: `dir` workspace: `default` was **discarded** because the lock expired due to timeout.\n\nTo `apply` this plan you must run `plan` again."
	mockVCS.VerifyWasCalledOnce().CreateComment(logger, baseRepo, 9, expComment, "")
}

func TestLockExpiryHandler_HandleExpiredLock_EmptyBaseRepoSkipsStatusAndComment(t *testing.T) {
	RegisterMockTestingT(t)
	ctrl := gomock.NewController(t)
	mockDB := dbmocks.NewMockDatabase(ctrl)
	mockWorkingDir := eventmocks.NewMockWorkingDir()
	mockVCS := vcsmocks.NewMockClient()

	lock := models.ProjectLock{
		Project:   models.NewProject("owner/repo", "dir", ""),
		Pull:      models.PullRequest{Num: 10},
		Workspace: "default",
	}

	// No DB or VCS calls expected.
	handler := &events.LockExpiryHandler{
		WorkingDir: mockWorkingDir,
		Database:   mockDB,
		VCSClient:  mockVCS,
	}

	logger := logging.NewNoopLogger(t)
	handler.HandleExpiredLock(logger, lock)
	mockVCS.VerifyWasCalled(Never()).CreateComment(Any[logging.SimpleLogging](), Any[models.Repo](), AnyInt(), AnyString(), AnyString())
}

func TestLockExpiryReaper_Run(t *testing.T) {
	RegisterMockTestingT(t)
	ctrl := gomock.NewController(t)
	mockLocker := lockingmocks.NewMockLocker(ctrl)
	mockDB := dbmocks.NewMockDatabase(ctrl)
	mockWorkingDir := eventmocks.NewMockWorkingDir()
	mockVCS := vcsmocks.NewMockClient()

	baseRepo := models.Repo{FullName: "owner/repo"}
	pull1 := models.PullRequest{Num: 1, BaseRepo: baseRepo}
	pull2 := models.PullRequest{Num: 2, BaseRepo: baseRepo}
	lock1 := models.ProjectLock{Project: models.NewProject("owner/repo", "dir1", ""), Pull: pull1, Workspace: "default"}
	lock2 := models.ProjectLock{Project: models.NewProject("owner/repo", "dir2", ""), Pull: pull2, Workspace: "staging"}

	mockLocker.EXPECT().UnlockExpiredLocks().Return([]models.ProjectLock{lock1, lock2}, nil)
	mockDB.EXPECT().UpdateProjectStatus(pull1, "default", "dir1", models.DiscardedPlanStatus).Return(nil)
	mockDB.EXPECT().UpdateProjectStatus(pull2, "staging", "dir2", models.DiscardedPlanStatus).Return(nil)

	logger := logging.NewNoopLogger(t)
	reaper := &events.LockExpiryReaper{
		Locker: mockLocker,
		Handler: &events.LockExpiryHandler{
			WorkingDir: mockWorkingDir,
			Database:   mockDB,
			VCSClient:  mockVCS,
		},
		Logger: logger,
	}

	reaper.Run()

	mockWorkingDir.VerifyWasCalledOnce().DeletePlan(logger, baseRepo, pull1, "default", "dir1", "")
	mockWorkingDir.VerifyWasCalledOnce().DeletePlan(logger, baseRepo, pull2, "staging", "dir2", "")
	mockVCS.VerifyWasCalled(Times(2)).CreateComment(Any[logging.SimpleLogging](), Eq(baseRepo), AnyInt(), AnyString(), Eq(""))
}

func TestLockExpiryReaper_Run_ErrorIsHandled(t *testing.T) {
	RegisterMockTestingT(t)
	ctrl := gomock.NewController(t)
	mockLocker := lockingmocks.NewMockLocker(ctrl)
	mockVCS := vcsmocks.NewMockClient()

	mockLocker.EXPECT().UnlockExpiredLocks().Return(nil, errors.New("db unavailable"))

	reaper := &events.LockExpiryReaper{
		Locker:  mockLocker,
		Handler: &events.LockExpiryHandler{VCSClient: mockVCS},
		Logger:  logging.NewNoopLogger(t),
	}

	reaper.Run()
	mockVCS.VerifyWasCalled(Never()).CreateComment(Any[logging.SimpleLogging](), Any[models.Repo](), AnyInt(), AnyString(), AnyString())
}

func TestLockExpiry_NoDuplicateCommentsBetweenReaperAndLazyTakeover(t *testing.T) {
	RegisterMockTestingT(t)
	database, err := boltdb.New(t.TempDir())
	Ok(t, err)
	t.Cleanup(func() { _ = database.Close() })

	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	now := base
	clock := func() time.Time { return now }
	database.SetClock(clock)

	client := locking.NewClient(database)
	client.SetClock(clock)

	mockWorkingDir := eventmocks.NewMockWorkingDir()
	mockVCS := vcsmocks.NewMockClient()
	logger := logging.NewNoopLogger(t)

	handler := &events.LockExpiryHandler{
		WorkingDir: mockWorkingDir,
		Database:   database,
		VCSClient:  mockVCS,
	}
	reaper := &events.LockExpiryReaper{
		Locker:  client,
		Handler: handler,
		Logger:  logger,
	}
	projectLocker := &events.DefaultProjectLocker{
		Locker:            client,
		NoOpLocker:        locking.NewNoOpLocker(),
		VCSClient:         mockVCS,
		ExecutableName:    "atlantis",
		LockExpiryHandler: handler,
	}

	baseRepo := models.Repo{FullName: "owner/repo"}
	proj := models.NewProject("owner/repo", "env/dev", "")
	pull1 := models.PullRequest{Num: 1, BaseRepo: baseRepo}
	pull2 := models.PullRequest{Num: 2, BaseRepo: baseRepo}

	// PR 1 acquires a 1h lock.
	res, err := projectLocker.TryLock(logger, pull1, models.User{Username: "alice"}, "default", proj, true, 1*time.Hour)
	Ok(t, err)
	Equals(t, true, res.LockAcquired)

	// Advance past TTL.
	now = base.Add(2 * time.Hour)

	// Lazy takeover by PR 2 evicts PR 1's expired lock and posts 1 comment on PR 1.
	res2, err := projectLocker.TryLock(logger, pull2, models.User{Username: "bob"}, "default", proj, true, 1*time.Hour)
	Ok(t, err)
	Equals(t, true, res2.LockAcquired)

	// Reaper runs immediately afterwards: PR 2's lock is fresh, PR 1's lock is gone -> no second comment.
	reaper.Run()

	expComment := "**Warning**: The plan for dir: `env/dev` workspace: `default` was **discarded** because the lock expired due to timeout.\n\nTo `apply` this plan you must run `plan` again."
	mockVCS.VerifyWasCalledOnce().CreateComment(logger, baseRepo, 1, expComment, "")
}
