```
       _          _          
 _   _| |_     __| |_      __
| | | | __|   / _` \ \ /\ / /
| |_| | |_   | (_| |\ V  V / 
 \__, |\__|___\__,_| \_/\_/  
 |___/   |_____| 
```

A Telegram bot that downloads videos by link and sends them straight to the chat.
Limits: ≤720p, ≤50MB, mp4 without re-encoding; powered by yt-dlp
(YouTube and hundreds of other sites).

## Commands

- `/start` — greeting
- `/stats` — statistics (admins only, see `admin_ids`)
- `/resetstats` — reset statistics (admins only)
- `/banuser <user_id>` / `/unbanuser <user_id>` — manage blocked users (admins only)
- `/banchat <chat_id>` / `/unbanchat <chat_id>` — manage blocked chats (admins only)
- `/banlist` — show blocked users and chats (admins only)
- send a link — download and delivery of the video

## Quick start (Docker, ghcr.io)

```bash
docker run -d \
  --name yt_dw \
  --restart unless-stopped \
  -v /var/tmp/yt_dw:/var/tmp/yt_dw \
  -e TELEGRAM_TOKEN="<token>" \
  -e TELEGRAM_ADMIN_IDS="<admin_id_1>,<admin_id_2>" \
  ghcr.io/drsdgdbye/yt_dw:v0.1.0
```

Release images are tagged with the version and the full commit SHA.

## Dev build

Dev image bakes in secrets from `application.dev.yaml` and cookies from
`script/cookies.txt` (both gitignored, so never shipped to prod).

```bash
docker build --build-arg PROFILE=dev -t yt_dw:dev .
docker run -d \
  --name yt_dw-dev \
  -v /var/tmp/yt_dw:/var/tmp/yt_dw \
  yt_dw:dev
```

Prod build (default, `--build-arg PROFILE=prod` or no flag) keeps the current
behavior: empty `application.yaml`, secrets via env, cookies from the mounted
`/var/tmp/yt_dw/cookies.txt`.

## Configuration

Required (one of two):

- `application.yaml` — `token`, `admin_ids`, `log` (see `application.yaml`)
- env vars: `TELEGRAM_TOKEN`, `TELEGRAM_ADMIN_IDS` (override YAML)

Optional:

- `script/cookies.txt` — 18+ / authenticated content (permissions 600).
  In the container it is mounted from the server (read-write, yt-dlp updates it):
  place the file on the VDS at `/var/tmp/yt_dw/cookies.txt`
  (e.g. `scp script/cookies.txt user@host:/var/tmp/yt_dw/cookies.txt`).
  Note: the container runs as root, so after the first write the file on the
  host becomes root-owned — update it via `sudo`.
- script env vars: `SAVE_DIR`, `RETRIES`, `FRAG_RETRIES`, `MAX_SIZE_MB`, etc.
- `log.level` / `log.format` in `application.yaml`

## Storage

Volume `/var/tmp/yt_dw` — persistent files (`stats.json`, `bans.json`,
`cookies.txt`) and a separate `media/` directory for downloads.

`stats.json` — bot statistics: new chats, processed items (links and carousel
media), successes/errors (per chat), top domains and domains per user.
Auto-saved every 30s and on shutdown; used by the `/stats` command and reset by
`/resetstats`.

`bans.json` — persistent lists of blocked user and chat IDs. Blocked updates
are ignored silently; administrators can manage the lists with the ban
commands above. In groups, `/banuser@<bot_username>` and the other ban commands
with a mention are accepted only when addressed to this bot. A failed save
leaves the previous ban list active.

## Production releases

Pushes to `main` and pull requests run tests. To deploy a release, tag a tested
commit already on `main` and push the tag:

```bash
git tag v0.1.0 <commit>
git push origin v0.1.0
```

CI runs the tests again, publishes the image, and deploys the exact build by
its image digest. After the deploy passes, publish GitHub Release notes for the
tag. Use a new patch version for fixes and a new minor version for features;
do not move a published tag.

To roll back on the VDS, pull the previous image by its recorded digest (or
version tag), then recreate `yt_dw` with that image and the same environment,
cookie mount and data volume as the CI deploy. Keep the current container
running until the previous image has been pulled.
