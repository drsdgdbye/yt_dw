#!/usr/bin/env bash
set -euo pipefail
: "${SAVE_DIR:?}" "${MEDIA_PROXY:?}"
cd "$SAVE_DIR"
ulimit -f 204800
mode=$1 url=$2 item=$3
args=(--ignore-config --no-cache-dir --no-warnings --quiet --proxy "$MEDIA_PROXY"
      --socket-timeout "${SOCKET_TIMEOUT:-20}" --retries "${RETRIES:-5}")
if [[ -x "$HOME/.deno/bin/deno" ]]; then
    args+=(--js-runtimes "deno:$HOME/.deno/bin/deno")
fi
# yt-dlp перезаписывает cookies при выходе. Каждый запуск работает с копией.
if [[ -s /app/script/cookies.txt ]]; then
    [[ -f cookies.txt ]] || cp /app/script/cookies.txt cookies.txt
    args+=(--cookies cookies.txt)
fi
if (( item > 0 )); then
    args+=(--playlist-items "$item")
elif [[ $mode != --list ]]; then
    args+=(--no-playlist --playlist-items 1)
fi
case "$mode" in
    --list)
        exec yt-dlp "${args[@]}" --simulate --ignore-no-formats-error --print '%(ext)s' -- "$url" ;;
    --metadata)
        exec yt-dlp "${args[@]}" --simulate --ignore-no-formats-error \
          --print '%(.{id,ext,thumbnail,duration,formats,is_live,format_id,filesize,filesize_approx,tbr,acodec,vcodec,width,height,has_drm})j' -- "$url" ;;
    --download)
        exec yt-dlp "${args[@]}" --no-simulate --abort-on-unavailable-fragments --downloader native \
          --fragment-retries "${FRAG_RETRIES:-10}" --concurrent-fragments "${CONCURRENT_FRAG:-3}" \
          --max-filesize 200M -f "$4" -o 'source.%(ext)s' --print 'after_move:%(filepath)s' -- "$url" ;;
    --photo)
        exec curl --disable --proxy "$MEDIA_PROXY" --noproxy '' --proto '=https' --max-filesize 10485760 \
          -fsSL --max-time 60 -o result.jpg -- "$url" ;;
    *) exit 2 ;;
esac
