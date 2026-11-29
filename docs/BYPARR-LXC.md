# Внешний Byparr в отдельном LXC

Выбранная схема: TorrentMonitor работает в своём LXC без локального браузера, Byparr запускается отдельно и доступен ему по внутренней сети на порту 8191. Встроенный экспериментальный Chromium выключен через `TMON_EMBEDDED_BROWSER=false`. Его код и старый профиль сохранены, автоматического возврата к нему нет.

Для последовательной установки обоих контейнеров используйте [полную инструкцию LXC](LXC-DEPLOYMENT.md). Ниже описаны особенности интеграции, тестовая установка WSL и отдельный пример сервиса Byparr.

## Подключение приложения

В `.env` приложения:

```ini
TMON_EMBEDDED_BROWSER=false
TMON_BYPARR_URL=http://IP_КОНТЕЙНЕРА_BYPARR:8191
TMON_BYPARR_TIMEOUT=120s
```

После изменения окружения перезапустите TorrentMonitor. Также адрес можно изменить в панели без перезапуска; сохранённые настройки панели имеют приоритет над окружением. Пока адрес пустой, при Cloudflare приложение возвращает понятную ошибку без запуска Chromium. В панели отображается «Ожидает подключения». Наличие адреса означает только наличие настройки.

## Контракт интеграции

Адаптер использует `POST /v1` с JSON `{"cmd":"request.get","url":"https://rutracker.org/...","maxTimeout":120000}`. API описан в [моделях Byparr](https://github.com/ThePhaseless/Byparr/blob/main/src/models.py). В проверенной текущей модели заявлена только GET-навигация; авторизованный `request.post` не предполагается.

Приложение получает cookies защиты Cloudflare и User-Agent, затем повторяет исходный HTTP-запрос самостоятельно. Логин, пароль и cookies авторизации RuTracker в Byparr не отправляются. Вход и получение торрент-файла выполняются прямыми POST-запросами к трекеру. При повторном отказе Cloudflare тема получает ошибку, её версия не помечается успешно сохранённой.

Подход проверен с реальным Byparr v3.1.1 в Debian WSL: тема 6942280, авторизация, корректный торрент 17 950 байт и повторная проверка без новой загрузки. Установка в отдельные LXC требует повторной приёмки: совпадение cookies и User-Agent не гарантирует совместимость при другом сетевом маршруте. Одинаковый внешний IP обоих контейнеров необходим для выбранной схемы. Прокси можно задать через панель TorrentMonitor: приложение использует его для RuTracker и передаёт те же параметры браузеру Byparr v3.1.1 через поддерживаемые заголовки запроса. Подробности и ограничения — в [SETTINGS.md](SETTINGS.md). Глобальный `PROXY_SERVER` Byparr должен соответствовать выбранному маршруту.

## Работающая тестовая установка в Debian WSL

- Версия: `v3.1.1`, commit `b041dd2998110fc61789ae65e2506bd5b79edba5`.
- Каталог: `/home/pavlov/.local/share/tmon-dev/byparr`.
- Отдельные Python 3.14 и `.venv`, зависимости установлены из `uv.lock`.
- Кеш браузера: `/home/pavlov/.local/share/tmon-dev/cache`.
- Сервис: `tmon-byparr-dev.service`, процесс запускается от `pavlov`.
- API: `http://127.0.0.1:8191`; доступ из внешней сети не открыт.
- TorrentMonitor: `TMON_BYPARR_URL=http://127.0.0.1:8191`, `TMON_EMBEDDED_BROWSER=false`.

Сервис запущен для тестов, автозапуск при загрузке Debian не включён. Управление из Windows:

```powershell
wsl -d Debian -- systemctl is-active tmon-byparr-dev.service
wsl -d Debian -- journalctl -u tmon-byparr-dev.service -n 30 --no-pager
wsl -d Debian -u root -- systemctl start tmon-byparr-dev.service
wsl -d Debian -u root -- systemctl stop tmon-byparr-dev.service
```

`scripts/setup-byparr-wsl.sh` воспроизводит клонирование проверенной версии и установку Python-окружения. Системные зависимости браузера, его загрузка и unit systemd описаны отдельно ниже и уже выполнены в текущей тестовой установке. Торрент и результаты приёмки хранятся в `.tools/live-check/`, которая исключена из Git. Тест не отправляет Telegram-сообщений; состояние рабочего списка тем не изменяется.

## Подготовка LXC

Для начала испытаний выделите отдельный непривилегированный Linux LXC: 2 vCPU, 2–4 ГБ RAM, 8–16 ГБ диска. Это исходный ориентир, а не измеренное потребление. Выберите ОС, поддерживаемую выбранным выпуском Byparr и его браузерными зависимостями. Проверьте доступное место `/dev/shm`: запуск браузера в LXC зависит от общей памяти и ограничений контейнера.

Установка ниже выполняется непосредственно в LXC, без Docker. Она подготовлена по [официальной инструкции](https://github.com/ThePhaseless/Byparr#local-install) и [Dockerfile](https://github.com/ThePhaseless/Byparr/blob/main/Dockerfile); на конкретном контейнере пока не выполнялась. Версия Python и команды загрузки браузера зависят от выбранного tag/commit, их нужно сверить после checkout.

## Пример установки с systemd

Команды выполняются от root внутри выделенного контейнера:

```sh
apt-get update
apt-get install -y --no-install-recommends git curl ca-certificates
useradd --system --create-home --home-dir /var/lib/byparr --shell /usr/sbin/nologin byparr
install -d -o byparr -g byparr -m 755 /var/cache/byparr /opt/byparr-python
install -d -m 700 /etc/byparr

# Установщик uv сначала сохраняется для просмотра.
curl --fail --location https://astral.sh/uv/install.sh -o /tmp/byparr-uv-install.sh
# Просмотреть файл, затем установить uv без изменения shell-профилей.
UV_INSTALL_DIR=/usr/local/bin UV_NO_MODIFY_PATH=1 sh /tmp/byparr-uv-install.sh

git clone https://github.com/ThePhaseless/Byparr.git /opt/byparr
cd /opt/byparr
# Заменить на согласованный стабильный tag или commit:
git checkout TAG_ИЛИ_COMMIT
chown -R byparr:byparr /opt/byparr

runuser -u byparr -- env HOME=/var/lib/byparr XDG_CACHE_HOME=/var/cache/byparr \
  UV_PYTHON_INSTALL_DIR=/opt/byparr-python UV_CACHE_DIR=/var/cache/byparr/uv \
  /usr/local/bin/uv sync --frozen --no-dev

# Системные зависимости браузера, команда требует root:
/opt/byparr/.venv/bin/playwright install-deps firefox

# Для выпуска с invisible-playwright, как в проверенном Dockerfile:
runuser -u byparr -- env HOME=/var/lib/byparr XDG_CACHE_HOME=/var/cache/byparr \
  /opt/byparr/.venv/bin/python -m invisible_playwright fetch
```

Скопируйте `deploy/byparr.env.example` в `/etc/byparr/byparr.env` с правами `600`, а `deploy/byparr.service` — в `/etc/systemd/system/byparr.service` с правами `644`. Проверьте пути выбранного выпуска и выполните:

```sh
systemctl daemon-reload
systemctl enable --now byparr
journalctl -u byparr -f
curl --fail http://127.0.0.1:8191/docs
```

Byparr может загружать GeoIP-данные перед открытием порта. `systemd active` само по себе не подтверждает готовность API. `/docs` проверяет готовность HTTP-сервера; `/health` дополнительно запускает браузерную проверку внешнего сайта и может занимать больше времени.

В сетевом экране разрешите входящий TCP 8191 только от адреса TorrentMonitor и при необходимости системы мониторинга. У `/v1` в проверенной конфигурации нет отдельной авторизации; наружу сервис не публикуется. Ключ `OWUI_API_KEY` относится к другому адресу `/load` и не защищает `/v1`.

## Приёмка

1. Проверить `/docs` из LXC TorrentMonitor.
2. Сравнить выходные IP обоих контейнеров.
3. Настроить `TMON_BYPARR_URL` и перезапустить приложение.
4. Проверить вход RuTracker, тему 6942280 и сохранённый `.torrent`.
5. Повторить проверку без изменения темы: новый файл и уведомление не должны появляться.
6. Проверить реальную доставку Telegram отдельным явно запущенным тестом.
7. Остановить Byparr, проверить понятную ошибку приложения, запустить сервис и проверить восстановление.

Автотесты адаптера проверяют GET-контракт, перенос cookies защиты и User-Agent, прямой POST авторизации, скачивание, отказ при неподтверждённом ответе и отсутствие запуска встроенного браузера. Отдельный приёмочный тест с реальными RuTracker и Byparr в WSL также пройден. Это подтверждение проверенного сценария, а не гарантия прохождения защиты на любом сайте или сетевом маршруте.
