// Copyright 2017 HootSuite Media Inc.
// SPDX-License-Identifier: Apache-2.0
// Modified hereafter by contributors to runatlantis/atlantis.
//
// Package locking handles locking projects when they have in-progress runs.
package locking

import (
	"errors"
	"regexp"
	"time"

	"github.com/runatlantis/atlantis/server/core/db"
	"github.com/runatlantis/atlantis/server/events/models"
)

// TryLockResponse results from an attempted lock.
type TryLockResponse struct {
	// LockAcquired is true if the lock was acquired from this call.
	LockAcquired bool
	// CurrLock is what project is currently holding the lock.
	CurrLock models.ProjectLock
	// LockKey is an identified by which to lookup and delete this lock.
	LockKey string
	// ExpiredLock is set when acquiring the lock evicted an expired lock
	// previously held by another pull request.
	ExpiredLock *models.ProjectLock
}

// Client is used to perform locking actions.
type Client struct {
	database db.Database
	now      func() time.Time
}

// SetClock overrides the clock used for lock creation and expiry checks (intended for tests).
func (c *Client) SetClock(fn func() time.Time) {
	c.now = fn
}

func (c *Client) currentTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

//go:generate go tool mockgen -package mocks -destination mocks/mock_locker.go . Locker

type Locker interface {
	TryLock(p models.Project, workspace string, pull models.PullRequest, user models.User) (TryLockResponse, error)
	TryLockWithTTL(p models.Project, workspace string, pull models.PullRequest, user models.User, ttl time.Duration) (TryLockResponse, error)
	Unlock(key string) (*models.ProjectLock, error)
	UnlockIfOwnedByPull(repo models.Repo, project models.Project, workspace string, pullNum int) (*models.ProjectLock, error)
	List() (map[string]models.ProjectLock, error)
	UnlockByPull(repo models.Repo, pullNum int) ([]models.ProjectLock, error)
	UnlockExpiredLocks() ([]models.ProjectLock, error)
	GetLock(key string) (*models.ProjectLock, error)
}

// NewClient returns a new locking client.
func NewClient(database db.Database) *Client {
	return &Client{
		database: database,
	}
}

// keyRegex matches and captures {repoFullName}/{path}/{workspace}/{projectName} where path can have multiple /'s in it.
var keyRegex = regexp.MustCompile(`^(.*?\/.*?)\/(.*)\/(.*)\/(.*)$`)

// TryLock attempts to acquire a lock to a project and workspace without a TTL.
func (c *Client) TryLock(p models.Project, workspace string, pull models.PullRequest, user models.User) (TryLockResponse, error) {
	return c.TryLockWithTTL(p, workspace, pull, user, 0)
}

// TryLockWithTTL attempts to acquire a lock to a project and workspace with an
// optional TTL. When ttl <= 0, the lock does not expire. If an existing lock
// held by another PR is expired, it is atomically evicted and returned in
// TryLockResponse.ExpiredLock so the caller can clean up its plan and comment.
func (c *Client) TryLockWithTTL(p models.Project, workspace string, pull models.PullRequest, user models.User, ttl time.Duration) (TryLockResponse, error) {
	now := c.currentTime().Local()
	lock := models.ProjectLock{
		Workspace: workspace,
		Time:      now,
		Project:   p,
		User:      user,
		Pull:      pull,
	}
	if ttl > 0 {
		lock.ExpiresAt = now.Add(ttl)
	}
	lockAcquired, currLock, err := c.database.TryLock(lock)
	if err != nil {
		return TryLockResponse{}, err
	}
	samePull := currLock.Pull.Num == pull.Num && currLock.Pull.BaseRepo.VCSHost == pull.BaseRepo.VCSHost
	if !lockAcquired && !samePull && currLock.IsExpired(now) {
		expiredLock, err := c.database.UnlockIfExpired(pull.BaseRepo, p, workspace, now)
		if err != nil {
			return TryLockResponse{}, err
		}
		if expiredLock != nil {
			lockAcquired, currLock, err = c.database.TryLock(lock)
			if err != nil {
				return TryLockResponse{ExpiredLock: expiredLock}, err
			}
			return TryLockResponse{
				LockAcquired: lockAcquired,
				CurrLock:     currLock,
				LockKey:      c.key(pull.BaseRepo, p, workspace),
				ExpiredLock:  expiredLock,
			}, nil
		}
		// Another caller (reaper or another PR) already released the expired
		// lock, or the owning PR refreshed it concurrently. Retry once to
		// acquire the free lock or return the refreshed CurrLock.
		lockAcquired, currLock, err = c.database.TryLock(lock)
		if err != nil {
			return TryLockResponse{}, err
		}
	}
	return TryLockResponse{
		LockAcquired: lockAcquired,
		CurrLock:     currLock,
		LockKey:      c.key(pull.BaseRepo, p, workspace),
	}, nil
}

// UnlockExpiredLocks atomically deletes and returns all expired project locks.
func (c *Client) UnlockExpiredLocks() ([]models.ProjectLock, error) {
	return c.database.UnlockExpiredLocks(c.currentTime().Local())
}

// Unlock attempts to unlock a project and workspace. If successful,
// a pointer to the now deleted lock will be returned. Else, that
// pointer will be nil. An error will only be returned if there was
// an error deleting the lock (i.e. not if there was no lock).
func (c *Client) Unlock(key string) (*models.ProjectLock, error) {
	repo, project, workspace, err := c.decodeKey(key)
	if err != nil {
		return nil, err
	}
	if scoped, ok := c.database.(db.RepoScopedLocks); ok {
		return scoped.UnlockInRepo(repo, project, workspace)
	}
	return c.database.Unlock(project, workspace)
}

// UnlockIfOwnedByPull unlocks project and workspace only when it is still owned by pullNum.
func (c *Client) UnlockIfOwnedByPull(repo models.Repo, project models.Project, workspace string, pullNum int) (*models.ProjectLock, error) {
	if scoped, ok := c.database.(db.RepoScopedLocks); ok {
		return scoped.UnlockInRepoIfOwnedByPull(repo, project, workspace, pullNum)
	}
	return c.database.UnlockIfOwnedByPull(project, workspace, pullNum)
}

// List returns a map of all locks with their lock key as the map key.
// The lock key can be used in GetLock() and Unlock().
func (c *Client) List() (map[string]models.ProjectLock, error) {
	m := make(map[string]models.ProjectLock)
	locks, err := c.database.List()
	if err != nil {
		return m, err
	}
	for _, lock := range locks {
		m[c.key(lock.Pull.BaseRepo, lock.Project, lock.Workspace)] = lock
	}
	return m, nil
}

// UnlockByPull deletes all locks associated with that pull request.
func (c *Client) UnlockByPull(repo models.Repo, pullNum int) ([]models.ProjectLock, error) {
	if scoped, ok := c.database.(db.RepoScopedLocks); ok {
		return scoped.UnlockByPullInRepo(repo, pullNum)
	}
	return c.database.UnlockByPull(repo.FullName, pullNum)
}

// GetLock attempts to get the lock stored at key. If successful,
// a pointer to the lock will be returned. Else, the pointer will be nil.
// An error will only be returned if there was an error getting the lock
// (i.e. not if there was no lock).
func (c *Client) GetLock(key string) (*models.ProjectLock, error) {
	repo, project, workspace, err := c.decodeKey(key)
	if err != nil {
		return nil, err
	}

	if scoped, ok := c.database.(db.RepoScopedLocks); ok {
		return scoped.GetLockInRepo(repo, project, workspace)
	}
	return c.database.GetLock(project, workspace)
}

func (c *Client) key(repo models.Repo, p models.Project, workspace string) string {
	if codec, ok := c.database.(db.LockKeyCodec); ok {
		return codec.LockKey(repo, p, workspace)
	}
	return models.GenerateLockKey(p, workspace)
}

func (c *Client) decodeKey(key string) (models.Repo, models.Project, string, error) {
	if codec, ok := c.database.(db.LockKeyCodec); ok {
		return codec.ParseLockKey(key)
	}
	p, workspace, err := c.lockKeyToProjectWorkspace(key)
	return models.Repo{FullName: p.RepoFullName}, p, workspace, err
}

func IsCurrentLocking(key string) ([]string, error) {
	matches := keyRegex.FindStringSubmatch(key)
	if len(matches) != 5 {
		return []string{}, errors.New("invalid key format")
	}
	return matches, nil
}

func (c *Client) lockKeyToProjectWorkspace(key string) (models.Project, string, error) {
	matches, err := IsCurrentLocking(key)
	if err != nil {
		return models.Project{}, "", err
	}
	return models.Project{RepoFullName: matches[1], Path: matches[2], ProjectName: matches[4]}, matches[3], nil
}

type NoOpLocker struct{}

// NewNoOpLocker returns a new lno operation lockingclient.
func NewNoOpLocker() *NoOpLocker {
	return &NoOpLocker{}
}

// TryLock attempts to acquire a lock to a project and workspace.
func (c *NoOpLocker) TryLock(p models.Project, workspace string, pull models.PullRequest, user models.User) (TryLockResponse, error) {
	return c.TryLockWithTTL(p, workspace, pull, user, 0)
}

// TryLockWithTTL is a no-op lock acquisition with TTL.
func (c *NoOpLocker) TryLockWithTTL(p models.Project, workspace string, _ models.PullRequest, _ models.User, _ time.Duration) (TryLockResponse, error) {
	return TryLockResponse{LockAcquired: true, CurrLock: models.ProjectLock{}, LockKey: c.key(p, workspace)}, nil
}

// UnlockExpiredLocks is a no-op when repo locking is disabled.
func (c *NoOpLocker) UnlockExpiredLocks() ([]models.ProjectLock, error) {
	return nil, nil
}

// Unlock attempts to unlock a project and workspace. If successful,
// a pointer to the now deleted lock will be returned. Else, that
// pointer will be nil. An error will only be returned if there was
// an error deleting the lock (i.e. not if there was no lock).
func (c *NoOpLocker) Unlock(_ string) (*models.ProjectLock, error) {
	return nil, nil
}

// UnlockIfOwnedByPull is a no-op for commands that do not use repository locks.
func (c *NoOpLocker) UnlockIfOwnedByPull(_ models.Repo, _ models.Project, _ string, _ int) (*models.ProjectLock, error) {
	return nil, nil
}

// List returns a map of all locks with their lock key as the map key.
// The lock key can be used in GetLock() and Unlock().
func (c *NoOpLocker) List() (map[string]models.ProjectLock, error) {
	m := make(map[string]models.ProjectLock)
	return m, nil
}

// UnlockByPull deletes all locks associated with that pull request.
func (c *NoOpLocker) UnlockByPull(_ models.Repo, _ int) ([]models.ProjectLock, error) {
	return []models.ProjectLock{}, nil
}

// GetLock attempts to get the lock stored at key. If successful,
// a pointer to the lock will be returned. Else, the pointer will be nil.
// An error will only be returned if there was an error getting the lock
// (i.e. not if there was no lock).
func (c *NoOpLocker) GetLock(_ string) (*models.ProjectLock, error) {
	return nil, nil
}

func (c *NoOpLocker) key(p models.Project, workspace string) string {
	return models.GenerateLockKey(p, workspace)
}
