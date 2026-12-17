// Copyright 2025 The Atlantis Authors
// SPDX-License-Identifier: Apache-2.0

package raw_test

import (
	"testing"
	"time"

	"github.com/runatlantis/atlantis/server/core/config/raw"
	"github.com/runatlantis/atlantis/server/core/config/valid"
	. "github.com/runatlantis/atlantis/testing"
)

func TestRepoLocks_UnmarshalYAML(t *testing.T) {
	repoLocksOnPlan := valid.RepoLocksOnPlanMode
	cases := []struct {
		description string
		input       string
		exp         raw.RepoLocks
	}{
		{
			description: "omit unset fields",
			input:       "",
			exp: raw.RepoLocks{
				Mode: nil,
				TTL:  nil,
			},
		},
		{
			description: "mode only",
			input: `
mode: on_plan
`,
			exp: raw.RepoLocks{
				Mode: &repoLocksOnPlan,
				TTL:  nil,
			},
		},
		{
			description: "ttl only",
			input: `
ttl: 2h30m
`,
			exp: raw.RepoLocks{
				Mode: nil,
				TTL:  String("2h30m"),
			},
		},
		{
			description: "all fields set",
			input: `
mode: on_plan
ttl: 24h
`,
			exp: raw.RepoLocks{
				Mode: &repoLocksOnPlan,
				TTL:  String("24h"),
			},
		},
	}

	for _, c := range cases {
		t.Run(c.description, func(t *testing.T) {
			var a raw.RepoLocks
			err := unmarshalString(c.input, &a)
			Ok(t, err)
			Equals(t, c.exp, a)
		})
	}
}

func TestRepoLocks_Validate(t *testing.T) {
	repoLocksDisabled := valid.RepoLocksDisabledMode
	repoLocksOnPlan := valid.RepoLocksOnPlanMode
	repoLocksOnApply := valid.RepoLocksOnApplyMode
	randomString := valid.RepoLocksMode("random_string")
	cases := []struct {
		description string
		input       raw.RepoLocks
		errContains *string
	}{
		{
			description: "nothing set",
			input:       raw.RepoLocks{},
			errContains: nil,
		},
		{
			description: "mode set to disabled",
			input: raw.RepoLocks{
				Mode: &repoLocksDisabled,
			},
			errContains: nil,
		},
		{
			description: "mode set to on_plan",
			input: raw.RepoLocks{
				Mode: &repoLocksOnPlan,
			},
			errContains: nil,
		},
		{
			description: "mode set to on_apply",
			input: raw.RepoLocks{
				Mode: &repoLocksOnApply,
			},
			errContains: nil,
		},
		{
			description: "mode set to random string",
			input: raw.RepoLocks{
				Mode: &randomString,
			},
			errContains: String("valid value"),
		},
		{
			description: "valid ttl duration",
			input: raw.RepoLocks{
				TTL: String("24h"),
			},
			errContains: nil,
		},
		{
			description: "valid ttl zero disables expiry",
			input: raw.RepoLocks{
				TTL: String("0s"),
			},
			errContains: nil,
		},
		{
			description: "valid ttl bare zero disables expiry",
			input: raw.RepoLocks{
				TTL: String("0"),
			},
			errContains: nil,
		},
		{
			description: "empty ttl rejected",
			input: raw.RepoLocks{
				TTL: String(""),
			},
			errContains: String("valid Go duration"),
		},
		{
			description: "malformed ttl rejected",
			input: raw.RepoLocks{
				TTL: String("invalid"),
			},
			errContains: String("invalid duration"),
		},
		{
			description: "negative ttl rejected",
			input: raw.RepoLocks{
				TTL: String("-5m"),
			},
			errContains: String("non-negative"),
		},
	}
	for _, c := range cases {
		t.Run(c.description, func(t *testing.T) {
			if c.errContains == nil {
				Ok(t, c.input.Validate())
			} else {
				ErrContains(t, *c.errContains, c.input.Validate())
			}
		})
	}
}

func TestRepoLocks_ToValid(t *testing.T) {
	repoLocksOnApply := valid.RepoLocksOnApplyMode
	twoHours := 2 * time.Hour
	zeroDur := time.Duration(0)
	cases := []struct {
		description string
		input       raw.RepoLocks
		exp         *valid.RepoLocks
	}{
		{
			description: "nothing set",
			input:       raw.RepoLocks{},
			exp:         &valid.DefaultRepoLocks,
		},
		{
			description: "mode set only",
			input: raw.RepoLocks{
				Mode: &repoLocksOnApply,
			},
			exp: &valid.RepoLocks{
				Mode: valid.RepoLocksOnApplyMode,
			},
		},
		{
			description: "ttl set only leaves mode empty for inheritance",
			input: raw.RepoLocks{
				TTL: String("2h"),
			},
			exp: &valid.RepoLocks{
				Mode: "",
				TTL:  &twoHours,
			},
		},
		{
			description: "ttl set to 0s explicitly disables ttl",
			input: raw.RepoLocks{
				TTL: String("0s"),
			},
			exp: &valid.RepoLocks{
				Mode: "",
				TTL:  &zeroDur,
			},
		},
		{
			description: "both mode and ttl set",
			input: raw.RepoLocks{
				Mode: &repoLocksOnApply,
				TTL:  String("2h"),
			},
			exp: &valid.RepoLocks{
				Mode: valid.RepoLocksOnApplyMode,
				TTL:  &twoHours,
			},
		},
	}
	for _, c := range cases {
		t.Run(c.description, func(t *testing.T) {
			Equals(t, c.exp, c.input.ToValid())
		})
	}
}
