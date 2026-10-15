# Backup workflows through MCP

Existing tools manage scoped profiles, destinations, schedules, runs and restores.
`verify_backup` now exposes the existing integrity-verification API. It queues work
on an agent and does not restore files. Poll `list_backup_restores` for completion;
a successful integrity check is not proof that a database dump can be restored.

## Configure a database-dump workflow

1. Identify the source agent, database engine and approved backup destination.
   Read `list_backup_profiles`, `list_backup_destinations`, `list_backup_storages`
   and the existing scripts. Do not guess IDs or credentials.
2. Create/review scripts using the existing script tools. A pre-script should use
   the database's native consistent dump mechanism, fail on every dump error, and
   write to a protected staging directory included in the profile's `paths`.
   Use a temporary filename and publish the finished dump atomically. Never back
   up live database data files as a substitute for a consistent database backup.
3. Store credentials through the approved protected mechanism on the source host
   (e.g. a service-account-readable PostgreSQL password file), not in MCP arguments,
   script source or stdout. Scripts run as the agent service account; confirm that
   account's filesystem/database privileges and platform support.
4. Attach the reviewed script IDs with `update_backup_profile`, using the current
   `expected_version` from `list_backup_profiles`. Example arguments (IDs are
   placeholders, not production targets):

```json
{
  "profile_id": 7,
  "expected_version": 4,
  "hooks": {
    "pre": {"script_id": 11, "timeout": 180},
    "post": {"script_id": 12, "timeout": 60},
    "pre_failure": "abort",
    "post_when": "always"
  }
}
```

`hooks` replaces the hook configuration: include both references when retaining
both; `{"pre":null,"post":null}` removes them. Timeouts are currently 1–180 seconds.
`pre_failure` is `abort` (recommended for dumps) or `continue`; `post_when` is
`always` or `success`. Error-only post hooks are not supported. For a dump that
cannot reliably finish inside 180 seconds, do not enable this inline workflow;
arrange and validate a separately scheduled dump job first.

An `always` post-script is appropriate for restarting a service stopped by the
pre-script; it must be idempotent. It cannot guarantee recovery after agent/host
failure. Use independent service recovery and monitoring. Do not use `always`
to delete the only staging dump after a failed backup. Hook history retains phase,
status and exit code, not arbitrary script stdout/stderr or expanded secrets.

5. New profiles are paused and require recovery-password setup in the RMM UI.
   Never transmit recovery passwords via MCP. Confirm recovery-key availability
   before enabling the schedule. Hook configuration/execution additionally requires
   script-execution permission and a reachable hook-capable source agent.
6. Start an approved test backup with `start_backup`, inspect `list_backup_runs`,
   then call `verify_backup` with `{"run_id":9,"source":"primary"}`. For a completed
   second copy use `"source":"replica"`. A different permitted `target_agent` needs
   the repository key. Verification consumes I/O and is marked as a modifying tool.
7. Obtain explicit approval for an actual restore, use an isolated destination,
   and validate the restored dump with the database engine. Never restore over a
   production database merely to test backup integrity.

No production jobs, scripts or destinations are provisioned by these code changes.
