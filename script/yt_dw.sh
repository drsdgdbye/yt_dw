#!/usr/bin/env bash
set -Eeuo pipefail

err() { echo "[ERROR]: $*" >&2; }
err_code() { echo "[CODE]: $*" >&2; }
info() { echo "[INFO]: $*"; }
debug() { echo "[DEBUG]: $*"; }
die_code() { err "$1"; err_code "$2"; exit "${3:-1}"; }
valid_id() { [[ "$1" =~ ^[[:alnum:]_-][[:alnum:]_.-]*$ && "$1" != "NA" ]]; }

usage() {
  cat >&2 <<USAGE
Usage: $(basename "$0") [--list|--item N] <url>
Скачивает видео или элемент поста:
- Папка: ${SAVE_DIR}
- Разрешение: <=720p (предпочтительно h264, но не строго; есть fallback)
- Контейнер: mp4 при возможности (без перекодирования)
- Cookies: из файла cookies.txt
USAGE
}

MODE="download"
ITEM=""
case "${1:-}" in
  --list)
    MODE="list"
    URL="${2:-}"
    ;;
  --item)
    MODE="item"
    ITEM="${2:-}"
    URL="${3:-}"
    ;;
  *)
    URL="${1:-}"
    ;;
esac

[[ -z "${URL}" ]] && { usage; exit 1; }
[[ "${MODE}" != "item" || "${ITEM}" =~ ^[1-9][0-9]*$ ]] || die_code "Некорректный номер элемента: ${ITEM}" "item_not_found"

SAVE_DIR="${SAVE_DIR:-/var/tmp/yt_dw/media}"

# Проверка зависимостей
command -v yt-dlp >/dev/null 2>&1 || die_code "Отсутствует yt-dlp" "missing_yt_dlp" 4
HAS_FFMPEG=0
if command -v ffmpeg >/dev/null 2>&1; then
  HAS_FFMPEG=1
else
  debug "Предупреждение: ffmpeg не найден — объединение/ремукс недоступны, попробую готовые форматы."
fi

# Сетевые параметры
RETRIES="${RETRIES:-5}"
FRAG_RETRIES="${FRAG_RETRIES:-10}"
SOCKET_TIMEOUT="${SOCKET_TIMEOUT:-20}"
CONCURRENT_FRAG="${CONCURRENT_FRAG:-5}"

# Каталог сохранения
mkdir -p "${SAVE_DIR}" 2>/dev/null || die_code "Не удалось создать каталог: ${SAVE_DIR}" "save_dir_error"

# Хост (информативная проверка)
HOST="$(printf '%s' "${URL}" | sed -E 's#^[a-zA-Z]+://##' | cut -d/ -f1 | cut -d: -f1 || true)"

if [[ -n "${HOST}" ]] && command -v ping >/dev/null 2>&1; then
    info "Проверяю доступность ${HOST}..."

    if ! ping -c 1 -W 2 "${HOST}" >/dev/null 2>&1; then
        info "${HOST} недоступен 😔"
        sleep 1s
        die_code "${HOST} недоступен." "host_unreachable"
    fi
fi

# Опциональные cookies: по умолчанию выключены; если есть cookies.txt рядом — используем.
NO_COOKIES="0"   # 1 — игнорировать cookies даже если файл существует
COOKIES_FILE="/app/script/cookies.txt"
DENO_PATH="$HOME/.deno/bin/deno"

if [[ "$NO_COOKIES" != "1" && -s "$COOKIES_FILE" ]]; then
  # Рекомендация по безопасным правам
  perm="$(stat -c '%a' "$COOKIES_FILE" 2>/dev/null || stat -f '%Lp' "$COOKIES_FILE" 2>/dev/null || echo "")"
  if [[ -n "$perm" && "$perm" != "600" && "$perm" != "400" ]]; then
    debug "ВНИМАНИЕ: установите права 600 на $COOKIES_FILE (содержит приватные данные)"
  fi
  debug "Использую cookies: $COOKIES_FILE"
else
  debug "Cookies отключены (по умолчанию)."
fi

if [[ -n "$DENO_PATH" && -x "$DENO_PATH" ]]; then
        debug "Использую js runtime: $DENO_PATH"
    else
        debug "ВНИМАНИЕ: для скачивания видео из Youtube требуется установленный js runtime. Например, Deno"
fi

PLAYLIST_ARGS=(--no-playlist)

if [[ "${MODE}" == "list" ]]; then
  list_exts="$(yt-dlp \
      --simulate --skip-download --ignore-no-formats-error --quiet --no-warnings \
      --cookies "${COOKIES_FILE}" \
      --js-runtimes "deno:${DENO_PATH}" \
      --socket-timeout "${SOCKET_TIMEOUT}" \
      --retries "${RETRIES}" \
      -o '%(id)s.%(ext)s' \
      --print "%(ext)s" \
      "${URL}" 2>/dev/null)" || die_code "Не удалось получить список медиа." "media_list_error"

  ITEMS=0
  while IFS= read -r ITEM_EXT; do
    [[ -z "${ITEM_EXT}" ]] && continue
    ITEMS=$((ITEMS + 1))
    if [[ "${ITEM_EXT}" == "NA" ]]; then
      printf '[MEDIA]: %d|photo\n' "${ITEMS}"
    else
      printf '[MEDIA]: %d|video\n' "${ITEMS}"
    fi
  done <<<"${list_exts}"

  if (( ITEMS == 0 )); then
    die_code "В посте нет медиа." "media_list_error"
  fi
  exit 0
fi

if [[ "${MODE}" == "item" ]]; then
  item_info="$(yt-dlp \
      --simulate --skip-download --ignore-no-formats-error --quiet --no-warnings \
      --cookies "${COOKIES_FILE}" \
      --js-runtimes "deno:${DENO_PATH}" \
      --socket-timeout "${SOCKET_TIMEOUT}" \
      --retries "${RETRIES}" \
      --playlist-items "${ITEM}" \
      -o '%(id)s.%(ext)s' \
      --print "%(ext)s|%(id)s|%(thumbnail)s" \
      "${URL}" 2>/dev/null | head -n1)" || die_code "Не удалось получить элемент ${ITEM}." "item_not_found"

  ITEM_EXT="" ITEM_ID="" ITEM_THUMB=""
  IFS='|' read -r ITEM_EXT ITEM_ID ITEM_THUMB <<<"${item_info}"
  if ! valid_id "${ITEM_ID}"; then
    die_code "Элемент ${ITEM} не найден." "item_not_found"
  fi

  if [[ "${ITEM_EXT}" == "NA" ]]; then
    command -v curl >/dev/null 2>&1 || die_code "Отсутствует curl" "missing_curl" 4
    info "Скачиваю фото..."
    curl -fsSL --max-time 60 -o "${SAVE_DIR}/${ITEM_ID}.jpg" "${ITEM_THUMB}" \
      || die_code "Не удалось скачать картинку." "photo_download_error"
    printf '[ID]: %s.jpg\n' "${ITEM_ID}"
    exit 0
  fi

  VID_ID="${ITEM_ID}"
  PLAYLIST_ARGS=(--playlist-items "${ITEM}")
  printf '[ID]: %s.%s\n' "${ITEM_ID}" "${ITEM_EXT}"
else
  sim_out="$(yt-dlp \
      --simulate --skip-download --quiet --no-warnings \
      --cookies "${COOKIES_FILE}" \
      --js-runtimes "deno:${DENO_PATH}" \
      --socket-timeout "${SOCKET_TIMEOUT}" \
      --retries "${RETRIES}" \
      --no-playlist \
      -o '%(id)s.%(ext)s' \
      --print "[ID]: %(id)s.%(ext)s" \
      "${URL}")"

  printf '%s\n' "${sim_out}"

  VID_ID="$(printf '%s\n' "${sim_out}" | sed -nE 's/^\[ID\]: (.*)\.[^.]+$/\1/p' | head -n1)"
  valid_id "${VID_ID}" || die_code "Не удалось определить ID видео." "video_id_error"
fi

# Формат: предпочитаем h264 ≤720p, далее любой ≤720p, затем любой best.
# Для наличия ffmpeg пробуем мердж в mp4, если совместимо.
if [[ "${HAS_FFMPEG}" -eq 1 ]]; then
  FORMAT="bv*[height<=720][vcodec~='^(avc1|h264)']+ba/b[height<=720][vcodec~='^(avc1|h264)']/bv*[width<=720][vcodec~='^(avc1|h264)']+ba/b[width<=720][vcodec~='^(avc1|h264)']/bv*[height<=720]+ba/b[height<=720]/bv*[width<=720]+ba/b[width<=720]/bv*[vcodec~='^(avc1|h264)']+ba/b[vcodec~='^(avc1|h264)']/b"
  MERGE_ARGS=(--merge-output-format mp4)
else
  # Без ffmpeg берём готовый единый поток (предпочт. mp4/h264), затем любой ≤720p, затем best
  FORMAT="b[height<=720][ext=mp4][vcodec~='^(avc1|h264)']/b[width<=720][ext=mp4][vcodec~='^(avc1|h264)']/b[height<=720]/b[width<=720]/b[vcodec~='^(avc1|h264)']/b"
  MERGE_ARGS=()
fi

MAX_SIZE_MB=50
MAX_SIZE_BYTES=$((MAX_SIZE_MB * 1024 * 1024))

# Ранняя оценка размера: не качаем, если выбранный формат заведомо больше лимита
SIZE_INFO="$(yt-dlp \
    --simulate --skip-download --quiet --no-warnings \
    -f "${FORMAT}" \
    "${MERGE_ARGS[@]}" \
    --cookies "${COOKIES_FILE}" \
    --js-runtimes "deno:${DENO_PATH}" \
    "${PLAYLIST_ARGS[@]}" \
    --retries "${RETRIES}" \
    --socket-timeout "${SOCKET_TIMEOUT}" \
    --print "[SIZE]: %(format_id)s|%(filesize)s|%(filesize_approx)s|%(tbr)s|%(duration)s" \
    "${URL}" 2>/dev/null | sed -n 's/^\[SIZE\]: //p' | head -n1)" || SIZE_INFO=""

SEL_FMT="" SEL_FS="" SEL_APPROX="" SEL_TBR="" SEL_DUR=""
IFS='|' read -r SEL_FMT SEL_FS SEL_APPROX SEL_TBR SEL_DUR <<<"${SIZE_INFO}"

EST_BYTES=""
if [[ "${SEL_FS}" =~ ^[0-9]+$ ]]; then
  EST_BYTES="${SEL_FS}"
elif [[ "${SEL_APPROX}" =~ ^[0-9]+$ ]]; then
  EST_BYTES="${SEL_APPROX}"
elif [[ "${SEL_TBR}" =~ ^[0-9]+(\.[0-9]+)?$ && "${SEL_DUR}" =~ ^[0-9]+(\.[0-9]+)?$ ]]; then
  EST_BYTES="$(awk -v tbr="${SEL_TBR}" -v dur="${SEL_DUR}" 'BEGIN { printf "%.0f", tbr * 1000 * dur / 8 }')"
fi

if [[ -n "${EST_BYTES}" ]] && (( EST_BYTES > MAX_SIZE_BYTES )); then
  EST_MB="$(awk -v b="${EST_BYTES}" 'BEGIN { printf "%.1f", b / 1024 / 1024 }')"
  debug "Оценка размера: ~${EST_MB}MB (формат ${SEL_FMT:-unknown})."
  die_code "Превышен лимит ${MAX_SIZE_MB}MB." "size_limit"
fi

# Убираем остатки предыдущих попыток для этого видео
rm -f "${SAVE_DIR}/${VID_ID}".*.part "${SAVE_DIR}/${VID_ID}".*.ytdl "${SAVE_DIR}/${VID_ID}".*.temp

info "Скачиваю..."

rc=0
yt-dlp \
  -f "${FORMAT}" \
  "${MERGE_ARGS[@]}" \
  --cookies "${COOKIES_FILE}" \
  --js-runtimes "deno:${DENO_PATH}" \
  "${PLAYLIST_ARGS[@]}" \
  --quiet \
  --no-warnings \
  --max-filesize "${MAX_SIZE_MB}M" \
  --retries "${RETRIES}" \
  --fragment-retries "${FRAG_RETRIES}" \
  --socket-timeout "${SOCKET_TIMEOUT}" \
  --concurrent-fragments "${CONCURRENT_FRAG}" \
  -o "${SAVE_DIR}/%(id)s.%(ext)s" \
  "${URL}" || rc=$?

if [[ "${rc}" -ne 0 ]]; then
  rm -f "${SAVE_DIR}/${VID_ID}".*
  die_code "yt-dlp завершился с ошибкой (код ${rc}). Остатки для ${VID_ID} удалены." "yt_dlp_error" "${rc}"
fi

total=0
for f in "${SAVE_DIR}/${VID_ID}".*; do
  [[ -e "${f}" ]] || continue
  total=$((total + $(stat -c '%s' "${f}") ))
done

if (( total == 0 )); then
  die_code "Превышен лимит ${MAX_SIZE_MB}MB." "size_limit"
fi

if (( total > MAX_SIZE_BYTES )); then
  rm -f "${SAVE_DIR}/${VID_ID}".*
  debug "Файл ${VID_ID}: ${total} байт при лимите ${MAX_SIZE_BYTES}."
  die_code "Превышен лимит ${MAX_SIZE_MB}MB." "size_limit"
fi

leftover=""
for f in "${SAVE_DIR}/${VID_ID}".*.part "${SAVE_DIR}/${VID_ID}".*.ytdl "${SAVE_DIR}/${VID_ID}".*.temp; do
  if [[ -e "${f}" ]]; then
    leftover=1
    break
  fi
done
if [[ -n "${leftover}" ]]; then
  rm -f "${SAVE_DIR}/${VID_ID}".*
  die_code "Скачивание для ${VID_ID} не завершено (остались временные файлы). Удалены." "incomplete_download"
fi
