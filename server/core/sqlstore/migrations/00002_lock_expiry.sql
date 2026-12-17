-- Copyright 2026 The Atlantis Authors
-- SPDX-License-Identifier: Apache-2.0

-- +goose Up

ALTER TABLE locks ADD COLUMN expires_at TIMESTAMP;
