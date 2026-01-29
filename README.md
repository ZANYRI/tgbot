# tgbot — YouTube downloader + re-sender (Go)

Коротко: бот слушает сообщения с YouTube ссылками, скачивает короткие видео (по умолчанию до 50M), отправляет их обратно в чат и удаляет файл с диска после успешной отправки.

Установка и запуск:

1. Установите Go >= 1.20
2. Установите yt-dlp и ffmpeg (пример для Debian/Ubuntu):

   sudo apt update && sudo apt install -y ffmpeg python3-pip
   pip3 install yt-dlp

3. Скопируйте `.env.example` в `.env` и внесите `TELEGRAM_TOKEN`.
4. Запустите бот:

   go run main.go

Docker:
- В Dockerfile уже установлен yt-dlp и ffmpeg, можно собрать образ и запускать контейнер с переменной окружения `TELEGRAM_TOKEN`.

Docker Compose (рекомендуется) ✅

- Пример `docker-compose.yml` добавлен в корень репозитория. Примеры команд:

  - Собрать образ и запустить в фоне:

    docker-compose up --build -d

  - Смотреть логи:

    docker-compose logs -f tgbot

  - Остановить и удалить контейнеры:

    docker-compose down

- Убедитесь, что `.env` заполнен (скопируйте из `.env.example` и внесите `TELEGRAM_TOKEN`).

Status & monitoring:
- Бот запускает HTTP статус‑эндпоинты:
  - `/health` — простая проверка здоровья (200 OK)
  - `/status` — возвращает JSON с метриками: uptime, active_downloads, total_downloads, successful_sends, failed_sends
- Порт по умолчанию: `8080` (можно изменить через `STATUS_PORT` в `.env`).

Примечания:
- По умолчанию используется ограничение файла `MAX_FILESIZE=50M`. Измените в `.env`, если нужно.
- Максимальное количество параллельных скачиваний можно задать через переменную `MAX_CONCURRENT_DOWNLOADS` (по умолчанию `2`).
- Автоматическое скачивание YouTube Shorts включено по умолчанию — переключается переменной `AUTO_DOWNLOAD_SHORTS` (значения `true/false`).
- Проект минимален и предназначен как пример/стартовая точка.

## Troubleshooting & Group Privacy ⚠️

- По умолчанию Telegram-боты имеют *privacy mode* (режим приватности) включённым для групп, поэтому бот получает только сообщения-команды (начинающиеся с `/`) и упоминания. Если вы хотите, чтобы бот реагировал на простые сообщения в группе (например, кто-то просто вставил YouTube-ссылку), есть два варианта:
  - Используйте команду `/dl <youtube_url>` в группе — это работает с privacy mode включённым. ✅
  - Отключите Group Privacy через BotFather: отправьте `/setprivacy`, выберите бота и нажмите `Disable`.

- Если при вставке ссылки ничего не происходит:
  1. Убедитесь, что бот добавлен в группу и имеет право читать сообщения.
  2. Попробуйте отправить `/dl <youtube_url>` — это быстро покажет, что бот получает команду.
  3. Посмотрите логи контейнера: `docker compose logs -f tgbot` — в логах бот теперь выводит входящие сообщения и шаги обработки.
  4. Проверьте `http://localhost:8080/status` — там отображаются метрики (total_downloads, successful_sends и т.д.).

Cookies / age-restricted & sign-in issues

- Иногда YouTube требует подтверждение ("Sign in to confirm you're not a bot") — в таком случае `yt-dlp` не сможет скачать видео без cookies.
- Решение: экспортируйте cookies из браузера и предоставьте их в контейнере.
  - Экспортируйте cookies в `cookies.txt` (см. https://github.com/yt-dlp/yt-dlp/wiki/Extractors#exporting-youtube-cookies )
  - Смонтируйте файл в контейнер и задайте переменную окружения `YT_DLP_COOKIES_PATH` у контейнера, например:

    docker compose run -e YT_DLP_COOKIES_PATH=/app/cookies.txt -v /path/on/host/cookies.txt:/app/cookies.txt tgbot

- Альтернатива: `YT_DLP_COOKIES_BROWSER=chrome|firefox` — попробует прочитать cookies напрямую из профиля браузера (не всегда доступно в контейнере).
- Бот пошлёт в чат понятное сообщение, если для скачивания требуются cookies.

