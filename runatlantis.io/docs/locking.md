# Locking

When `plan` is run, the directory and Terraform workspace are **Locked** until the pull request is merged or closed, or the plan is manually deleted.

If another user attempts to `plan` for the same directory and workspace in a different pull request
they'll see this error:

![Lock Comment](./images/lock-comment.png)

Which links them to the pull request that holds the lock.

::: warning NOTE
Only the directory in the repo and Terraform workspace are locked, not the whole repo.
:::

Atlantis also checks the global apply lock before running `atlantis apply`. If Atlantis cannot reach the lock backend while checking that global lock, it fails closed and rejects the apply until the backend is reachable again.

## Why

1. Because `atlantis apply` is being done before the pull request is merged, after
an apply your `main` branch does not represent the most up-to-date version of your infrastructure
anymore. With locking, you can ensure that no other changes will be made until the
pull request is merged.

::: tip Why not apply on merge?
Sometimes `terraform apply` fails. If the apply were to fail after the pull
request was merged, you would need to create a new pull request to fix it.
With locking + applying on the branch, you effectively mimic merging to main
but with the added ability to re-plan/apply multiple times if things don't work.
:::
2. If there is already a `plan` in progress, other users won't see a plan that
will be made invalid after the in-progress plan is applied.

## Viewing Locks

To view locks, go to the URL that Atlantis is hosted at:

![Locks View](./images/locks-ui.png)

You can click on a lock to view its details:

<p align="center">
    <img src="./images/lock-detail-ui.png" alt="Lock Detail View" height="400px">
</p>

## Unlocking

The project and workspace will be automatically unlocked when the PR is merged or closed.

To unlock the project and workspace without completing an `apply` and merging, comment `atlantis unlock` on the PR,
or click the link at the bottom of the plan comment to discard the plan and delete the lock where
it says **"To discard this plan click here"**:

![Locks View](./images/lock-delete-comment.png)

The link will take you to the lock detail view where you can click **Discard Plan and Unlock**
to delete the lock.

<p align="center">
    <img src="./images/lock-detail-ui.png" alt="Lock Detail View" height="400px">
</p>

Once a plan is discarded, you'll need to run `plan` again prior to running `apply` when you go back to that pull request.

## Lock Expiration (TTL)

By default, PR/project locks remain held until the pull request is merged or closed, or the lock is manually unlocked. You can configure a time-to-live (TTL) so abandoned or stale PR locks expire automatically.

### Server Default

Set `--lock-ttl` (or `ATLANTIS_LOCK_TTL` / YAML `lock-ttl`) using any valid non-negative Go duration string (for example, `24h`, `4h30m`, or `30m`). Leave empty or set to `0` to disable lock expiration by default.

```bash
atlantis server --lock-ttl="24h"
```

### Per-Repo and Per-Project Overrides

Override the server default via `repo_locks.ttl` in `repos.yaml` or `atlantis.yaml` (when `repo_locks` is listed in `allowed_overrides`):

```yaml
repos:
  - id: github.com/owner/repo
    repo_locks:
      ttl: 4h
```

Setting `ttl: 0s` explicitly disables lock expiration for a repository or project even when a server-wide `--lock-ttl` is configured. Setting only `ttl` preserves the inherited `repo_locks.mode`, and setting only `mode` preserves the inherited `repo_locks.ttl`.

### Expiration Behavior

- **Refresh on re-plan:** Running `plan` again on the pull request currently holding the lock refreshes its timestamp and TTL expiration.
- **Automatic cleanup:** When a lock expires, Atlantis releases the lock, deletes the saved plan file (both local and external plan store, if configured), marks the project's plan status as discarded, and posts a comment on the pull request noting that the plan was discarded due to lock timeout.
- **Existing locks:** Changing `--lock-ttl` or `repo_locks.ttl` affects newly acquired or refreshed locks; existing locks keep their stored expiration time.
- **Scope:** Lock TTL applies only to PR/project locks and does not affect the global apply lock.

## Relationship to Terraform State Locking

Atlantis does not conflict with [Terraform State Locking](https://developer.hashicorp.com/terraform/language/state/locking). Under the hood, all
Atlantis is doing is running `terraform plan` and `apply` and so all of the
locking built in to those commands by Terraform isn't affected.

In more detail, Terraform state locking locks the state while you run `terraform apply`
so that multiple applies can't run concurrently. Atlantis's locking is at a higher
level because it prevents multiple pull requests from working on the same state.

## Locking and Drift Detection

When drift detection or remediation runs via the [API](api-endpoints.md) with `PR: 0` (non-PR workflow), Atlantis still acquires and releases working directory locks to prevent concurrent operations on the same project. However, since these operations are not associated with a pull request, they do not create PR-level locks visible in the Locks UI. The working directory lock is released automatically after each drift detection or remediation operation completes.
