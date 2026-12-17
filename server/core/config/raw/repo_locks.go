// Copyright 2025 The Atlantis Authors
// SPDX-License-Identifier: Apache-2.0

package raw

import (
	"errors"
	"fmt"
	"time"

	validation "github.com/go-ozzo/ozzo-validation/v4"
	"github.com/runatlantis/atlantis/server/core/config/valid"
)

type RepoLocks struct {
	Mode *valid.RepoLocksMode `yaml:"mode,omitempty" json:"mode,omitempty"`
	TTL  *string              `yaml:"ttl,omitempty" json:"ttl,omitempty"`
}

func (a RepoLocks) ToValid() *valid.RepoLocks {
	var v valid.RepoLocks

	if a.Mode != nil {
		v.Mode = *a.Mode
	} else if a.TTL == nil {
		// Preserve backward compatibility for empty repo_locks: {}.
		v.Mode = valid.DefaultRepoLocksMode
	}

	if a.TTL != nil {
		d, err := time.ParseDuration(*a.TTL)
		if err == nil && d >= 0 {
			v.TTL = &d
		}
	}

	return &v
}

func (a RepoLocks) Validate() error {
	validTTL := func(value any) error {
		ttlPtr := value.(*string)
		if ttlPtr == nil {
			return nil
		}
		if *ttlPtr == "" {
			return errors.New("must be a valid Go duration (e.g. 24h, 30m, 0s)")
		}
		d, err := time.ParseDuration(*ttlPtr)
		if err != nil {
			return fmt.Errorf("invalid duration %q: %w", *ttlPtr, err)
		}
		if d < 0 {
			return errors.New("must be non-negative")
		}
		return nil
	}
	res := validation.ValidateStruct(&a,
		// If a.Mode is nil, this should still pass validation.
		validation.Field(&a.Mode, validation.In(valid.RepoLocksDisabledMode, valid.RepoLocksOnPlanMode, valid.RepoLocksOnApplyMode)),
		validation.Field(&a.TTL, validation.By(validTTL)),
	)
	return res
}
