# yt_dw — инструкции для агентов

Telegram-бот (один бинарник, `main.go` в корне): принимает ссылку в чате,
скачивает видео через `bash script/yt_dw.sh` (yt-dlp) и отправляет обратно.
Лимиты: MP4 H.264/yuv420p с AAC при наличии звука, ≤50 МиБ. Ограничение 720p и 30 FPS только при перекодировании видео.

## CodeGraph

- Если в корне есть `.codegraph/`, начинай поиск и изучение кода с `codegraph_explore` (передавай корень репозитория в `projectPath`). Перед правкой проверь через него затронутые функции и их вызовы.
- Если MCP недоступен, используй `codegraph explore "<вопрос или имена символов>"` из корня. Если индекса нет, используй обычный поиск. Для локальной инициализации: `codegraph init --yes .`.

## Команды

- `go test ./...` — основной прогон; ровно это делает CI. Тесты офлайн: сеть, Telegram и yt-dlp не нужны.
- Перед завершением: `gofmt -l .`, `go vet ./...`, `go build ./...`, `go test -race ./...` (всё проходит на go1.26).
- `gofmt -l .` уже выдаёт `config/config.go` — это давний долг. Форматировать только файлы своих изменений.
- Один тест: `go test ./internal/telegram -run TestHandler_Link -v`.
- Запуск `go run .` — из корня репозитория: `application.yaml` и `script/yt_dw.sh` читаются относительно CWD. Нужна запись в `/var/lib/yt_dw` и `/var/tmp/yt_dw/media`.

## Устройство

- `main.go` связывает downloader, filestore, stats, bans и Telegram. Временные задания — `/var/tmp/yt_dw/media/job-<номер>/` внутри контейнера, после отправки вызывается `Result.Cleanup`. Постоянные файлы (`statistics.json`, `bans.json`, cookies) размещай относительно `dataDir` (`/var/lib/yt_dw`); не удаляй этот каталог при очистке. Старый `stats.json` игнорируется. `/stats` — Markdown в личном чате администратора, до 200 последних ошибок и полные агрегаты.
- Пакеты по домену: `internal/bans` (постоянные списки заблокированных пользователей/чатов), `internal/downloader` (запуск скрипта), `internal/filestore`, `internal/stats` (JSON, автосейв раз в 30 с и по ctx; username и домены по юзерам для `/stats`; «Обработано» = успешно + неуспешно, каждый элемент карусели — отдельная обработка), `internal/telegram` (handler/client/messages), `internal/validator`, `internal/logger`.
- `telegram.BotClient` — интерфейс для ручных моков (`mock_test.go`); `downloader.Downloader` и `filestore.FileStore` — интерфейсы, которые потребляет `telegram`.

## Контракт Go ↔ yt_dw.sh

- Аргументы: режим, URL, индекс (0 для обычного видео), выбранный формат для `--download`. stdout: `--list` — расширения по строкам, `--metadata` — JSON, `--download` — итоговый путь, `--photo` сохраняет `result.jpg`. Go определяет прогресс, код и этап ошибки; stderr не публикуется. При изменении контракта обновить `downloader_test.go`.
- Instagram: callback `ig:<shortcode>:<N>` или `ig:<shortcode>:all:<count>`. Старое `:all` вызывает List повторно.
- Текстовый выбор по чату и пользователю живёт 10 минут, в группе — ответ на клавиатуру. Альбомы до 10 элементов, два параллельно. На Linux открытый файл доступен после Cleanup: освобождай слот задания до скачивания следующего элемента.
- Go передаёт `SAVE_DIR`, `MEDIA_PROXY`; параметры сети `RETRIES`, `FRAG_RETRIES`, `SOCKET_TIMEOUT`, `CONCURRENT_FRAG`. Нужны bash, yt-dlp, curl, nice, ffprobe и ffmpeg с libx264 и AAC. Deno в `$HOME/.deno/bin/deno`.
- Go оценивает размер потоков до загрузки, контролирует размер задания и проверяет результат через ffprobe. Лимит исходника 200 МиБ, цель сжатия 48 МиБ. Реальный тест: `YT_DW_MEDIA_TEST=1 go test ./internal/downloader -run TestRealFFmpeg`.

## Конфигурация

- `application.yaml`: `telegram.token`, `telegram.admin_ids`, `log.level`, `log.format`. Env `TELEGRAM_TOKEN` и `TELEGRAM_ADMIN_IDS` (через запятую) переопределяют YAML.
- `application.dev.yaml` и `script/cookies.txt` в gitignore — секреты не коммитить.
- `bans.json` должен содержать массивы `users` и `chats`. Ошибка записи откатывает изменение в памяти. Администраторы проходят ban middleware; бан-команды с `@username` выполняются только для имени этого бота.

## Docker и CI

- `docker build --build-arg PROFILE=dev` запекает `application.dev.yaml`; prod берёт секреты из env. Общие для пользователей cookies — `/var/lib/yt_dw/cookies/{instagram,youtube}.txt` в едином томе данных. `internal/cookies` готовит рабочую копию, объединяет изменения и хранит диагностику в `status.json`. Не логировать значения cookies.
- Образ берёт ffmpeg и ffprobe из Debian, yt-dlp и deno — latest.
- `.github/workflows/ci-cd.yaml`: push/PR в `main` запускает тесты; только тег `vX.Y.Z` на коммите из `main` запускает сборку образа и SSH-деплой по digest. Линтера, vet и `-race` в CI нет — гонять локально.
- И Git-тег, и заголовок GitHub Release должны состоять только из версии `vX.Y.Z` (major.minor.patch, например `v1.3.2`). Описание изменений пиши только в тексте релиза. Уже опубликованные теги и заголовки не переименовывай.

## Соглашения

- Комментарии/godoc — на русском, тексты бота, отчёты, уведомления и идентификаторы — на английском, коммиты — английский императив.
- Тесты: без assert-библиотек, моки руками, table-driven с `t.Run`, временные файлы через `t.TempDir`; ничего, что требует сеть или внешние бинарники.
