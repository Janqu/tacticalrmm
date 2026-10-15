# Proxmox detection, guest inventory and backups

Install the updated QDT RMM Agent as root **on each Proxmox VE host**. An agent
inside a VM/container cannot back up its siblings. Update the Go API and frontend
as well; no database migration is required.

The Linux agent identifies a Proxmox VE host from `pveversion` and the local
`/etc/pve/local -> nodes/<node>` configuration directory. A Debian host or a
Proxmox kernel alone does not qualify. At each normal hardware inventory check-in,
it reads the local QEMU and LXC lists through `pvesh get /nodes/<node>/qemu` and
`.../lxc`, with a 15-second deadline and bounded output. No API token is needed.

The device table marks these hosts with an orange Proxmox badge and VM/LXC
counts. Click the badge to expand the guest overview; the host summary shows the
same table. Searching for Proxmox, a guest name or ID finds its host. Guests are
inventory entries under their host, not additional RMM agent identities. Their
name, ID, type, status, CPU, memory and disk capacity are shown with the collection
time. These are inventory snapshots, not a live telemetry feed; offline hosts
and partial collection errors are labeled. Use the existing hardware refresh to
request another collection. The `proxmox` inventory travels through the existing
WMI telemetry and is exposed only within the host's existing access scope.

In the host's Backup tab, create/edit a profile and click **Vom Gerät laden**.
Select individual `Proxmox VM` / `Proxmox LXC` entries and save the profile.
Manual sources use `proxmox://qemu/100` or `proxmox://lxc/101`. File sources may
coexist in the same profile. Existing schedules, encryption, storage destinations
and retention apply. Old agents are rejected before dispatch.

The agent discovers local guests through `/etc/pve/local`, then runs `vzdump`
with snapshot mode and zstd compression, one selected guest at a time. It never
falls back to stopping a guest. Missing/migrated guests, failed exports, empty
archives and upload errors fail the run; no successful manifest is published.
Guest IDs remain pinned to the selected host/profile and are not followed across
cluster migrations. New guests must be explicitly selected.

Archives are staged under `<agent ProgramDir>/backup/proxmox-staging` and removed
after upload or failure. Provision space for a full compressed guest archive per
concurrent run. A dedicated filesystem mounted at this directory avoids using
the host's root filesystem. After a host crash, inspect orphaned staging folders
and remove them only when no corresponding backup is running.

These are full guest exports, not PBS incremental backups. Existing transport
deduplication still applies, but compression can limit reuse between exports.
File exclusions in the QDT profile do not filter guest archives. Proxmox's guest
disk/mount backup flags and its vzdump configuration still apply. In particular,
LXC bind/device mounts are not included; additional managed volume mount points
require `backup=1`. Running LXC guests need snapshot-capable storage for included
volumes. VM consistency benefits from a configured/running QEMU guest agent.
See the [official backup documentation](https://pve.proxmox.com/pve-docs/chapter-vzdump.html).

## Restore

Use the existing restore dialog to restore the archive into a new directory.
The archive is recorded under `proxmox/qemu/<ID>/` or `proxmox/lxc/<ID>/` within
the restore directory. The agent does not automatically import or overwrite a
guest. Import on Proxmox using an unused guest ID and an appropriate storage:

```sh
qmrestore /restore/proxmox/qemu/100/vzdump-qemu-100-<timestamp>.vma.zst 900 --storage local-lvm
pct restore 901 /restore/proxmox/lxc/101/vzdump-lxc-101-<timestamp>.tar.zst --storage local-lvm
```

## Validation

Agent tests exercise discovery, argument validation, VM/LXC archive handling,
encrypted upload and byte-for-byte archive restore using a simulated `vzdump`.
Failure, empty archive, symlink, missing guest and cancellation paths are checked.
API tests cover source validation and rejection of unsupported agents.

A real Proxmox export/import remains a required deployment smoke test: back up
one disposable VM and LXC, restore both to unused IDs, then verify boot and guest
data. No live Proxmox backup or restore was executed during implementation.
