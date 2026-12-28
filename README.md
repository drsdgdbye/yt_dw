```
       _          _          
 _   _| |_     __| |_      __
| | | | __|   / _` \ \ /\ / /
| |_| | |_   | (_| |\ V  V / 
 \__, |\__|___\__,_| \_/\_/  
 |___/   |_____| 
```

A Telegram bot that downloads videos by link and sends them straight to the chat.
MP4 (H.264/yuv420p, AAC if audio is present), ≤50 MiB; powered by yt-dlp
(YouTube and hundreds of other sites).

## Commands

For Instagram carousels, choose a button or type `3 1 5` or `All` within 10 minutes.
In groups, reply to the picker. Each user selects from their latest picker in that chat.
Photos and videos are sent together in selection order, without duplicates, in albums
of up to ten. If only one item is available, it is sent individually.

- `/start` — greeting
- `/stats` — statistics (admins only, see `admin_ids`)
- `/resetstats` — reset statistics (admins only)
- `/banuser <user_id>` / `/unbanuser <user_id>` — manage blocked users (admins only)
- `/banchat <chat_id>` / `/unbanchat <chat_id>` — manage blocked chats (admins only)
- `/banlist` — show blocked users and chats (admins only)
- send a link — download and delivery of the video

## Quick start (Docker, ghcr.io)

```bash
sudo install -d -m 0700 /var/lib/yt_dw
docker run -d \
  --name yt_dw \
  --restart unless-stopped \
  --mount type=bind,src=/var/lib/yt_dw,dst=/var/lib/yt_dw \
  -e TELEGRAM_TOKEN="<token>" \
  -e TELEGRAM_ADMIN_IDS="<admin_id_1>,<admin_id_2>" \
  ghcr.io/drsdgdbye/yt_dw:v1.3.3
```

Release images are tagged with the version and the full commit SHA.

## Dev build

Dev image bakes in `application.dev.yaml`. Cookies are runtime files in both profiles.

```bash
docker build --build-arg PROFILE=dev -t yt_dw:dev .
sudo install -d -m 0700 /var/lib/yt_dw-dev
docker run -d \
  --name yt_dw-dev \
  --mount type=bind,src=/var/lib/yt_dw-dev,dst=/var/lib/yt_dw \
  yt_dw:dev
```

Prod build (default, `--build-arg PROFILE=prod` or no flag) keeps the current
behavior: empty `application.yaml`, secrets via env, cookies from the mounted
`/var/lib/yt_dw/cookies/` directory.

## Configuration

Required (one of two):

- `application.yaml` — `token`, `admin_ids`, `log` (see `application.yaml`)
- env vars: `TELEGRAM_TOKEN`, `TELEGRAM_ADMIN_IDS` (override YAML)

Optional:

- Put Netscape cookie files `instagram.txt` and `youtube.txt` in
  `/var/lib/yt_dw/cookies/` (directory 0700, files 0600). All bot users share
  the account of the matching service, including access to private posts.
  Instagram starts without cookies and retries once with a usable session only
  when sign-in is explicitly required. The initial result fixes the mode for
  the rest of the operation, including the active carousel picker. A challenge,
  rate limit, empty response or JSON parse failure never triggers a mode switch.
  YouTube still uses its configured cookies first. `/stats` separates successful
  anonymous requests from successful requests with cookies.
  The old combined `cookies.txt` is ignored. Replace individual files atomically
  to renew a revoked session. Successful yt-dlp calls merge cookie changes;
  the bot does not log in or guarantee session renewal. `/stats` shows local
  expiry and source limits. A public download does not prove a valid login.
  Source status persists in `cookies/status.json` independently of `/resetstats`.
  Admins receive status changes; expiry checks run hourly without network calls.
  On rate limits the bot uses Retry-After when exposed by yt-dlp, otherwise
  waits 1, 5, 15, then 30 minutes per service. Other sites run anonymously.
- script env vars: `RETRIES`, `FRAG_RETRIES`, `SOCKET_TIMEOUT`, `CONCURRENT_FRAG`.
- `log.level` / `log.format` in `application.yaml`

## Storage

Back up `/var/lib/yt_dw` (`statistics.json`, optional `bans.json`, `cookies/`)
with restricted access. Temporary jobs live in `/var/tmp/yt_dw/media` inside
the container only. For native runs both paths must be writable by the bot.

Before upgrading an existing VDS from v1.3.2, back up the old state and create
`/var/lib/yt_dw` and its `cookies` subdirectory as root (0700). Only for this
first migration, create an empty `.migration-pending` file inside the new data
directory. The workflow requires passwordless sudo for migration. It stops the
old container, copies and compares the statistics, optional bans and three cookie
files, then switches mounts. Keep the old directory until verification. To run
a pre-migration image after cutover, mount the **current** host data directory
at `/var/tmp/yt_dw` inside that old image, not the stale host copy.

`statistics.json` starts fresh in v1.1.0. Legacy `stats.json` is ignored.
Auto-saved every 30s and on shutdown; `/resetstats` resets all counters.
Admins can request `/stats` privately for a Markdown report of users, chats,
sources, processing methods, error counts and the last 200 errors (including
media IDs rather than URLs for supported publications). Each carousel item counts separately.

Run only one bot per volume: startup removes stale temporary `job-<number>` folders.
Four active jobs share two download slots and one conversion slot. HTTPS downloads
use a local CONNECT proxy to public addresses on port 443. Source files are limited
to 200 MiB. Compatible videos keep their original resolution; smaller ready streams
are preferred over encoding. FFmpeg remuxes or converts incompatible streams and
targets 48 MiB for oversized inputs, up to 720p and 30 fps when encoding video.
Direct MP4 streams with missing codec metadata are checked before resorting to
known incompatible streams. Compatibility-only video encoding uses CRF 23.
From v1.3.1, `/stats` includes processing by source and conversion reasons.
Requires bash, curl, yt-dlp, nice, ffprobe and ffmpeg with libx264 and AAC.

`bans.json` — persistent lists of blocked user and chat IDs. Blocked updates
are ignored silently; administrators can manage the lists with the ban
commands above. In groups, `/banuser@<bot_username>` and the other ban commands
with a mention are accepted only when addressed to this bot. A failed save
leaves the previous ban list active.

## Production releases

Pushes to `main` and pull requests run tests. To deploy a release, tag a tested
commit already on `main` and push the tag:

```bash
git tag v1.2.1 <commit>
git push origin v1.2.1
```

CI runs the tests again, publishes the image, and deploys the exact build by
its image digest. After the deploy passes, publish GitHub Release notes for the
tag. Use a new patch version for fixes and a new minor version for features;
do not move a published tag.

To roll back on the VDS, pull the previous image by its recorded digest (or
version tag), then recreate `yt_dw` with that image and the same environment,
cookie mount and data volume as the CI deploy. Keep the current container
running until the previous image has been pulled.
