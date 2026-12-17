// Copyright 2025 The Atlantis Authors
// SPDX-License-Identifier: Apache-2.0

package web_templates

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/runatlantis/atlantis/server/jobs"
	. "github.com/runatlantis/atlantis/testing"
)

func TestIndexTemplate(t *testing.T) {
	var buf bytes.Buffer
	err := IndexTemplate.Execute(&buf, IndexData{
		Locks: []LockIndexData{
			{
				LockPath:           "lock path",
				RepoFullName:       "repo full name",
				PullNum:            1,
				Path:               "path",
				Workspace:          "workspace",
				Time:               time.Now(),
				TimeFormatted:      "2006-01-02 15:04:05",
				ExpiresAt:          time.Now().Add(time.Hour),
				ExpiresAtFormatted: "2006-01-02 16:04:05",
			},
			{
				LockPath:      "lock path 2",
				RepoFullName:  "repo full name 2",
				PullNum:       2,
				Path:          "path2",
				Workspace:     "workspace2",
				Time:          time.Now(),
				TimeFormatted: "2006-01-02 15:04:05",
			},
		},
		ApplyLock: ApplyLockData{
			Locked:        true,
			Time:          time.Now(),
			TimeFormatted: "2006-01-02 15:04:05",
		},
		AtlantisVersion: "v0.0.0",
		CleanedBasePath: "/path",
		PullToJobMapping: []jobs.PullInfoWithJobIDs{
			{
				Pull: jobs.PullInfo{
					PullNum:      1,
					Repo:         "repo",
					RepoFullName: "repo full name",
					ProjectName:  "project name",
					Path:         "path",
					Workspace:    "workspace",
				},
				JobIDInfos: []jobs.JobIDInfo{
					{JobID: "job id", JobIDUrl: "job id url", JobDescription: "job description", Time: time.Now(), TimeFormatted: "02-01-2006 15:04:05", JobStep: "job step"},
				},
			},
		},
	})
	Ok(t, err)
	rendered := buf.String()
	Assert(t, strings.Contains(rendered, "2006-01-02 16:04:05"), "expected formatted expiration time in index template")
	Assert(t, strings.Contains(rendered, `<span class="lock-expires">-</span>`), "expected dash placeholder when expiration is unset")
}

func TestLockTemplate(t *testing.T) {
	t.Run("without expiration", func(t *testing.T) {
		var buf bytes.Buffer
		err := LockTemplate.Execute(&buf, LockDetailData{
			LockKeyEncoded:  "lock key encoded",
			LockKey:         "lock key",
			PullRequestLink: "https://example.com",
			LockedBy:        "locked by",
			Workspace:       "workspace",
			AtlantisVersion: "v0.0.0",
			CleanedBasePath: "/path",
			RepoOwner:       "repo owner",
			RepoName:        "repo name",
		})
		Ok(t, err)
		Assert(t, !strings.Contains(buf.String(), "Expires At:"), "did not expect Expires At row when unset")
	})

	t.Run("with expiration", func(t *testing.T) {
		var buf bytes.Buffer
		err := LockTemplate.Execute(&buf, LockDetailData{
			LockKeyEncoded:     "lock key encoded",
			LockKey:            "lock key",
			PullRequestLink:    "https://example.com",
			LockedBy:           "locked by",
			Workspace:          "workspace",
			ExpiresAt:          time.Now().Add(time.Hour),
			ExpiresAtFormatted: "2006-01-02 16:04:05",
			AtlantisVersion:    "v0.0.0",
			CleanedBasePath:    "/path",
			RepoOwner:          "repo owner",
			RepoName:           "repo name",
		})
		Ok(t, err)
		rendered := buf.String()
		Assert(t, strings.Contains(rendered, "Expires At:"), "expected Expires At label")
		Assert(t, strings.Contains(rendered, "2006-01-02 16:04:05"), "expected formatted expiration time")
	})
}

func TestProjectJobsTemplate(t *testing.T) {
	err := ProjectJobsTemplate.Execute(io.Discard, ProjectJobData{
		AtlantisVersion: "v0.0.0",
		ProjectPath:     "project path",
		CleanedBasePath: "/path",
	})
	Ok(t, err)
}

func TestProjectJobsErrorTemplate(t *testing.T) {
	err := ProjectJobsTemplate.Execute(io.Discard, ProjectJobsError{
		AtlantisVersion: "v0.0.0",
		ProjectPath:     "project path",
		CleanedBasePath: "/path",
	})
	Ok(t, err)
}

func TestGithubAppSetupTemplate(t *testing.T) {
	err := GithubAppSetupTemplate.Execute(io.Discard, GithubSetupData{
		Target:          "target",
		Manifest:        "manifest",
		ID:              1,
		Key:             "key",
		WebhookSecret:   "webhook secret",
		URL:             "https://example.com",
		CleanedBasePath: "/path",
	})
	Ok(t, err)
}
