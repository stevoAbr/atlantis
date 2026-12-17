// Copyright 2025 The Atlantis Authors
// SPDX-License-Identifier: Apache-2.0

package valid

import "time"

// RepoLocksMode enum
type RepoLocksMode string

var DefaultRepoLocksMode = RepoLocksOnPlanMode
var DefaultRepoLocks = RepoLocks{
	Mode: DefaultRepoLocksMode,
}

const (
	RepoLocksDisabledMode RepoLocksMode = "disabled"
	RepoLocksOnPlanMode   RepoLocksMode = "on_plan"
	RepoLocksOnApplyMode  RepoLocksMode = "on_apply"
)

type RepoLocks struct {
	Mode RepoLocksMode
	TTL  *time.Duration
}

// EffectiveTTL returns the configured TTL duration, or 0 if unset.
func (r RepoLocks) EffectiveTTL() time.Duration {
	if r.TTL == nil {
		return 0
	}
	return *r.TTL
}
