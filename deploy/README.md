# Hornex: deployment runbook

Only the administrator installs these files. The CI identity must never update them.
This is an upgrade from the pinned v1.3.3 image, not an installer for a fresh server.
Require backward-compatible data formats for automatic releases. Before a schema
change stop and plan a maintenance window, verified backup and explicit restore;
container rollback does not revert writes to `/var/lib/yt_dw`.

1. Back up `/var/lib/yt_dw` with root-only access. Provision `/etc/yt_dw` (0700)
   and `runtime.env` (0600, root) with only `TELEGRAM_TOKEN` and `TELEGRAM_ADMIN_IDS`.
   Replace via a temporary file in the same directory and rename. Never print it.
2. Install Cosign v3.1.7 linux-amd64 in `/usr/local/libexec/yt_dw/cosign` (root:root 0755),
   SHA256 `51c91de4d1a42872db0067b48518175e8cb08f6c1d53c21bdc8cb1c552f53afe`.
   Run `sudo bash deploy/install.sh` from a reviewed root-owned staging directory.
   It enables boot recovery, not an application restart. Verify with `visudo -c`.
3. Root owns `/var/lib/deploy-yt-dw/.ssh/authorized_keys` and its parents. Install
   only `restrict,command="/usr/local/libexec/yt_dw/gateway"` followed by the dedicated
   Ed25519 public key. Revoke this identity by disabling this entry. No extra groups.
4. Environment `production`: tag policy `v*.*.*`, secret `DEPLOY_SSH_KEY`, variables
   `DEPLOY_HOST`, `DEPLOY_USER=deploy-yt-dw`, `DEPLOY_KNOWN_HOSTS` (verified host key).
   Require PR + test on main and immutable admin-created version tags. Review every
   workflow change: the issuer, repository, workflow path, push event, version,
   SHA and ancestry checks trust that workflow. Publish lightweight tags only.
   Re-run **only the failed deploy job** for the same signed digest, never rebuild
   a released tag. A disconnected SSH client can report failure while the unit finishes.
5. Inspect `journalctl -u yt-dw-release -u yt-dw-recover` and root-only
   `/var/lib/yt_dw-deploy/state.json`. Check `docker inspect -f '{{.State.Status}} {{.RestartCount}}' yt_dw`.
   The healthcheck tracks the actual polling loop after startup, not external service availability.
   v1.3.3 has no HEALTHCHECK; its compatibility check is process stability only.
6. To resume an interrupted transition use `sudo systemctl start yt-dw-recover`.
   To switch to the previously verified local image, run
   `sudo /usr/local/libexec/yt_dw/deploy rollback`. The release high-water mark stays
   in place. Only one stopped previous container is kept, with restart disabled.
   Inspect retained digests on cleanup errors; never prune globally.

Local checks: `docker build -t yt-dw-check .` then
`YT_DW_DEPLOY_TEST=1 python3 -B -m unittest discover -s deploy` on a disposable
Docker host. Fixtures use unique names, fake settings, no network and temporary data.
