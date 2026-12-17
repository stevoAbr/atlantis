// Copyright 2017 HootSuite Media Inc.
// SPDX-License-Identifier: Apache-2.0
// Modified hereafter by contributors to runatlantis/atlantis.

package events_test

import (
	"fmt"
	"testing"
	"time"

	. "github.com/petergtz/pegomock/v4"
	dbmocks "github.com/runatlantis/atlantis/server/core/db/mocks"
	"github.com/runatlantis/atlantis/server/core/locking"
	"github.com/runatlantis/atlantis/server/core/locking/mocks"
	"github.com/runatlantis/atlantis/server/events"
	eventmocks "github.com/runatlantis/atlantis/server/events/mocks"
	"github.com/runatlantis/atlantis/server/events/models"
	"github.com/runatlantis/atlantis/server/events/vcs"
	"github.com/runatlantis/atlantis/server/events/vcs/github"
	vcsmocks "github.com/runatlantis/atlantis/server/events/vcs/mocks"
	"github.com/runatlantis/atlantis/server/logging"
	. "github.com/runatlantis/atlantis/testing"
	"go.uber.org/mock/gomock"
)

func TestDefaultProjectLocker_TryLockWhenLocked(t *testing.T) {
	ctrl := gomock.NewController(t)
	var githubClient *github.Client
	mockClient := vcs.NewClientProxy(githubClient, nil, nil, nil, nil, nil)
	mockLocker := mocks.NewMockLocker(ctrl)
	locker := events.DefaultProjectLocker{
		Locker:         mockLocker,
		VCSClient:      mockClient,
		ExecutableName: "atlantis",
	}
	expProject := models.Project{}
	expWorkspace := "default"
	expPull := models.PullRequest{}
	expUser := models.User{}

	lockingPull := models.PullRequest{
		Num: 2,
	}
	mockLocker.EXPECT().TryLockWithTTL(expProject, expWorkspace, expPull, expUser, time.Duration(0)).Return(
		locking.TryLockResponse{
			LockAcquired: false,
			CurrLock: models.ProjectLock{
				Pull: lockingPull,
			},
			LockKey: "",
		},
		nil,
	)
	res, err := locker.TryLock(logging.NewNoopLogger(t), expPull, expUser, expWorkspace, expProject, true, 0)
	link, _ := mockClient.MarkdownPullLink(lockingPull)
	Ok(t, err)
	Equals(t, &events.TryLockResponse{
		LockAcquired:      false,
		LockFailureReason: fmt.Sprintf("This project is currently locked by an unapplied plan from pull %s. To continue, delete the lock from %s or apply that plan and merge the pull request.\n\nOnce the lock is released, comment `atlantis plan` here to re-plan.", link, link),
	}, res)
}

func TestDefaultProjectLocker_TryLockWhenLockedCustomExecutableName(t *testing.T) {
	ctrl := gomock.NewController(t)
	var githubClient *github.Client
	mockClient := vcs.NewClientProxy(githubClient, nil, nil, nil, nil, nil)
	mockLocker := mocks.NewMockLocker(ctrl)
	customExecutableName := "atlantis-my-custom-name"
	locker := events.DefaultProjectLocker{
		Locker:         mockLocker,
		VCSClient:      mockClient,
		ExecutableName: customExecutableName,
	}
	expProject := models.Project{}
	expWorkspace := "default"
	expPull := models.PullRequest{}
	expUser := models.User{}

	lockingPull := models.PullRequest{
		Num: 2,
	}
	mockLocker.EXPECT().TryLockWithTTL(expProject, expWorkspace, expPull, expUser, time.Duration(0)).Return(
		locking.TryLockResponse{
			LockAcquired: false,
			CurrLock: models.ProjectLock{
				Pull: lockingPull,
			},
			LockKey: "",
		},
		nil,
	)
	res, err := locker.TryLock(logging.NewNoopLogger(t), expPull, expUser, expWorkspace, expProject, true, 0)
	link, _ := mockClient.MarkdownPullLink(lockingPull)
	Ok(t, err)
	Equals(t, &events.TryLockResponse{
		LockAcquired:      false,
		LockFailureReason: fmt.Sprintf("This project is currently locked by an unapplied plan from pull %s. To continue, delete the lock from %s or apply that plan and merge the pull request.\n\nOnce the lock is released, comment `%s plan` here to re-plan.", link, link, customExecutableName),
	}, res)
}

func TestDefaultProjectLocker_TryLockWhenLockedSamePull(t *testing.T) {
	ctrl := gomock.NewController(t)
	var githubClient *github.Client
	mockClient := vcs.NewClientProxy(githubClient, nil, nil, nil, nil, nil)
	mockLocker := mocks.NewMockLocker(ctrl)
	locker := events.DefaultProjectLocker{
		Locker:         mockLocker,
		VCSClient:      mockClient,
		ExecutableName: "atlantis",
	}
	expProject := models.Project{}
	expWorkspace := "default"
	expPull := models.PullRequest{Num: 2}
	expUser := models.User{}

	lockingPull := models.PullRequest{
		Num: 2,
	}
	lockKey := "key"
	mockLocker.EXPECT().TryLockWithTTL(expProject, expWorkspace, expPull, expUser, time.Duration(0)).Return(
		locking.TryLockResponse{
			LockAcquired: false,
			CurrLock: models.ProjectLock{
				Pull: lockingPull,
			},
			LockKey: lockKey,
		},
		nil,
	)
	mockLocker.EXPECT().UnlockIfOwnedByPull(expPull.BaseRepo, expProject, expWorkspace, expPull.Num).Return(nil, nil)
	res, err := locker.TryLock(logging.NewNoopLogger(t), expPull, expUser, expWorkspace, expProject, true, 0)
	Ok(t, err)
	Equals(t, true, res.LockAcquired)

	// UnlockFn should work.
	err = res.UnlockFn()
	Ok(t, err)
}

func TestDefaultProjectLocker_TryLockUnlocked(t *testing.T) {
	ctrl := gomock.NewController(t)
	var githubClient *github.Client
	mockClient := vcs.NewClientProxy(githubClient, nil, nil, nil, nil, nil)
	mockLocker := mocks.NewMockLocker(ctrl)
	locker := events.DefaultProjectLocker{
		Locker:         mockLocker,
		VCSClient:      mockClient,
		ExecutableName: "atlantis",
	}
	expProject := models.Project{}
	expWorkspace := "default"
	expPull := models.PullRequest{Num: 2}
	expUser := models.User{}

	lockingPull := models.PullRequest{
		Num: 2,
	}
	lockKey := "key"
	mockLocker.EXPECT().TryLockWithTTL(expProject, expWorkspace, expPull, expUser, time.Duration(0)).Return(
		locking.TryLockResponse{
			LockAcquired: true,
			CurrLock: models.ProjectLock{
				Pull: lockingPull,
			},
			LockKey: lockKey,
		},
		nil,
	)
	mockLocker.EXPECT().UnlockIfOwnedByPull(expPull.BaseRepo, expProject, expWorkspace, expPull.Num).Return(nil, nil)
	res, err := locker.TryLock(logging.NewNoopLogger(t), expPull, expUser, expWorkspace, expProject, true, 0)
	Ok(t, err)
	Equals(t, true, res.LockAcquired)

	// UnlockFn should work.
	err = res.UnlockFn()
	Ok(t, err)
}

func TestDefaultProjectLocker_TryLockRepoLockingDisabledUnlockUsesNoOpLocker(t *testing.T) {
	ctrl := gomock.NewController(t)
	var githubClient *github.Client
	mockClient := vcs.NewClientProxy(githubClient, nil, nil, nil, nil, nil)
	mockLocker := mocks.NewMockLocker(ctrl)
	mockNoOpLocker := mocks.NewMockLocker(ctrl)
	locker := events.DefaultProjectLocker{
		Locker:         mockLocker,
		NoOpLocker:     mockNoOpLocker,
		VCSClient:      mockClient,
		ExecutableName: "atlantis",
	}
	expProject := models.Project{}
	expWorkspace := "default"
	expPull := models.PullRequest{Num: 2}
	expUser := models.User{}
	lockKey := "key"

	mockNoOpLocker.EXPECT().TryLockWithTTL(expProject, expWorkspace, expPull, expUser, time.Duration(0)).Return(
		locking.TryLockResponse{
			LockAcquired: true,
			CurrLock:     models.ProjectLock{},
			LockKey:      lockKey,
		},
		nil,
	)
	mockNoOpLocker.EXPECT().UnlockIfOwnedByPull(expPull.BaseRepo, expProject, expWorkspace, expPull.Num).Return(nil, nil)

	res, err := locker.TryLock(logging.NewNoopLogger(t), expPull, expUser, expWorkspace, expProject, false, 0)
	Ok(t, err)
	Equals(t, true, res.LockAcquired)

	err = res.UnlockFn()
	Ok(t, err)
}

func TestDefaultProjectLocker_RepoLocking(t *testing.T) {
	var githubClient *github.Client
	mockClient := vcs.NewClientProxy(githubClient, nil, nil, nil, nil, nil)
	expProject := models.Project{}
	expWorkspace := "default"
	expPull := models.PullRequest{Num: 2}
	expUser := models.User{}
	lockKey := "key"

	tests := []struct {
		name        string
		repoLocking bool
		setup       func(locker *mocks.MockLocker, noOpLocker *mocks.MockLocker)
	}{
		{
			"enable repo locking",
			true,
			func(locker *mocks.MockLocker, noOpLocker *mocks.MockLocker) {
				locker.EXPECT().TryLockWithTTL(expProject, expWorkspace, expPull, expUser, time.Duration(0)).Return(
					locking.TryLockResponse{
						LockAcquired: true,
						CurrLock:     models.ProjectLock{},
						LockKey:      lockKey,
					},
					nil,
				)
				// noOpLocker has no EXPECT — gomock will fail if it's called
			},
		},
		{
			"disable repo locking",
			false,
			func(locker *mocks.MockLocker, noOpLocker *mocks.MockLocker) {
				noOpLocker.EXPECT().TryLockWithTTL(expProject, expWorkspace, expPull, expUser, time.Duration(0)).Return(
					locking.TryLockResponse{
						LockAcquired: true,
						CurrLock:     models.ProjectLock{},
						LockKey:      lockKey,
					},
					nil,
				)
				// locker has no EXPECT — gomock will fail if it's called
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockLocker := mocks.NewMockLocker(ctrl)
			mockNoOpLocker := mocks.NewMockLocker(ctrl)
			locker := events.DefaultProjectLocker{
				Locker:         mockLocker,
				NoOpLocker:     mockNoOpLocker,
				VCSClient:      mockClient,
				ExecutableName: "atlantis",
			}
			tt.setup(mockLocker, mockNoOpLocker)
			res, err := locker.TryLock(logging.NewNoopLogger(t), expPull, expUser, expWorkspace, expProject, tt.repoLocking, 0)
			Ok(t, err)
			Equals(t, true, res.LockAcquired)
		})
	}
}

func TestDefaultProjectLocker_TryLockEvictsExpiredLockAndCleansUp(t *testing.T) {
	RegisterMockTestingT(t)
	ctrl := gomock.NewController(t)
	mockLocker := mocks.NewMockLocker(ctrl)
	mockDB := dbmocks.NewMockDatabase(ctrl)
	mockVCS := vcsmocks.NewMockClient()
	mockWorkingDir := eventmocks.NewMockWorkingDir()

	baseRepo := models.Repo{FullName: "owner/repo"}
	oldPull := models.PullRequest{Num: 1, BaseRepo: baseRepo}
	newPull := models.PullRequest{Num: 2, BaseRepo: baseRepo}
	proj := models.NewProject("owner/repo", "env/dev", "dev")
	expiredLock := models.ProjectLock{
		Project:   proj,
		Pull:      oldPull,
		Workspace: "default",
	}

	ttl := 30 * time.Minute
	mockLocker.EXPECT().TryLockWithTTL(proj, "default", newPull, models.User{}, ttl).Return(
		locking.TryLockResponse{
			LockAcquired: true,
			CurrLock:     models.ProjectLock{Project: proj, Pull: newPull, Workspace: "default"},
			LockKey:      "key",
			ExpiredLock:  &expiredLock,
		},
		nil,
	)
	mockDB.EXPECT().UpdateProjectStatus(oldPull, "default", "env/dev", models.DiscardedPlanStatus).Return(nil)
	expComment := "**Warning**: The plan for dir: `env/dev` workspace: `default` was **discarded** because the lock expired due to timeout.\n\nTo `apply` this plan you must run `plan` again."

	locker := events.DefaultProjectLocker{
		Locker:         mockLocker,
		VCSClient:      mockVCS,
		ExecutableName: "atlantis",
		LockExpiryHandler: &events.LockExpiryHandler{
			WorkingDir: mockWorkingDir,
			Database:   mockDB,
			VCSClient:  mockVCS,
		},
	}

	logger := logging.NewNoopLogger(t)
	res, err := locker.TryLock(logger, newPull, models.User{}, "default", proj, true, ttl)
	Ok(t, err)
	Equals(t, true, res.LockAcquired)
	mockWorkingDir.VerifyWasCalledOnce().DeletePlan(logger, baseRepo, oldPull, "default", "env/dev", "dev")
	mockVCS.VerifyWasCalledOnce().CreateComment(logger, baseRepo, 1, expComment, "")
}
