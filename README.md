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

Use the same image locally. Mount an untracked development configuration at runtime.

```bash
docker build -t yt_dw:dev .
sudo install -d -m 0700 /var/lib/yt_dw-dev
docker run -d \
  --name yt_dw-dev \
  --mount type=bind,src="$PWD/application.dev.yaml",dst=/app/application.yaml,readonly \
  --mount type=bind,src=/var/lib/yt_dw-dev,dst=/var/lib/yt_dw \
  yt_dw:dev
```

Production uses an empty `application.yaml`, secrets via env, cookies from the mounted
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

The restricted deployer requires an existing v1.3.3 installation with this mount.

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

## Media runtime updates

`Dockerfile.runtime` owns Debian, FFmpeg, curl, yt-dlp and Deno. The application
pins its base by digest, independent of GitHub cache eviction. The initial pin
uses the signed v1.4.0 image until the first standalone runtime is published;
its `/app` files are replaced, not executed during builds. Keep this digest
available in GHCR while pinned. Do not chain application releases as bases.

1. Change versions and checksums in `Dockerfile.runtime` via PR. The Media runtime
   workflow rebuilds on merge, monthly for OS fixes, or manually on `main`.
   It signs the resulting image and prints its immutable reference in the summary.
2. On first publication, make `ghcr.io/drsdgdbye/yt_dw-runtime` public and verify
   an anonymous pull so forks and local developers need no registry credentials.
3. Verify the candidate against the workflow's commit and open a PR replacing
   `ARG RUNTIME` in `Dockerfile` with the exact reference from the summary:

   ```sh
   cosign verify --certificate-identity https://github.com/drsdgdbye/yt_dw/.github/workflows/runtime.yaml@refs/heads/main \
     --certificate-oidc-issuer https://token.actions.githubusercontent.com \
     --certificate-github-workflow-sha "$COMMIT" -a "commit=$COMMIT" "$RUNTIME"
   ```

4. Review the pin and release as usual. A runtime build alone never changes
   production. The first release after a runtime refresh may require a full pull.
   Keep both current and rollback dependencies. For local testing before publication:

   ```sh
   docker build -f Dockerfile.runtime -t yt-dw-runtime:check .
   docker build --build-arg RUNTIME=yt-dw-runtime:check -t yt-dw-check .
   YT_DW_DEPLOY_TEST=1 python3 -B -m unittest discover -s deploy
   ```

## Production releases

Pushes to `main` and pull requests run tests. To deploy a release, tag a tested
commit already on `main` and push the tag:

```bash
git tag v1.2.1 <commit>
git push origin v1.2.1
```

CI runs the tests again, publishes and signs the image, and requests deployment by
digest. See [production runbook](deploy/README.md). After the deploy passes, publish GitHub Release notes for the
tag. Use a new patch version for fixes and a new minor version for features;
do not move a published tag.

Use the version alone for both the tag and release title. Rollback is admin-only.
