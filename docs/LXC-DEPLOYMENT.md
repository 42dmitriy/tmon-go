# Развёртывание TorrentMonitor и Byparr в Proxmox LXC

Схема состоит из двух непривилегированных контейнеров Debian 12/13 amd64: TorrentMonitor хранит темы и отправляет уведомления, Byparr выполняет защитные проверки. Docker не используется. Встроенный браузер TorrentMonitor выключен. Основные примеры ниже используют Debian 12; для Debian 13 выбирайте соответствующий standard-шаблон. 29 ноября панель TorrentMonitor запущена пользователем в Debian 13 CT 110, доступность Byparr CT 109 подтверждена HTTP 200; полная цепочка в этих LXC пока не принята.

Связка проверена в Debian WSL с Byparr v3.1.1: вход RuTracker, получение корректного торрента темы 6942280 и повторная проверка без новой загрузки. Установка в Proxmox по этой инструкции требует отдельной приёмки на целевом узле.

## 1 План контейнеров и сети

Все ID и адреса ниже — примеры. Перед выполнением замените их на свободные значения своей сети.

| Параметр | TorrentMonitor | Byparr |
|---|---|---|
| CT ID | 210 | 211 |
| Hostname | tmon | byparr |
| ОС | Debian 12 amd64 | Debian 12 amd64 |
| CPU | 1 ядро | 2 ядра |
| RAM | 1024 МБ | 4096 МБ |
| Swap | 512 МБ | 1024 МБ |
| Диск | 8 ГБ | 16 ГБ |
| Тип | Unprivileged | Unprivileged |
| Nesting | Включён | Включён |
| Пример IP | 192.168.1.210/24 | 192.168.1.211/24 |
| Шлюз в примере | 192.168.1.1 | 192.168.1.1 |
| Сервис | TCP 8080 | TCP 8191 |

Ресурсы — стартовый ориентир для небольшой установки. Память Byparr расходуется на браузер и временные данные. Файлы содержимого раздач пока не скачиваются: TorrentMonitor сохраняет только `.torrent`. Дисковое место для будущего торрент-клиента планируется отдельно.

Оба контейнера должны выходить к RuTracker через один внешний IP. Используйте статические IP или DHCP reservations. Панель открывается с рабочего компьютера; API Byparr доступен только TorrentMonitor и администраторам.

## 2 Создание контейнеров в Proxmox

На узле Proxmox откройте хранилище с шаблонами → **CT Templates → Templates**, загрузите доступный шаблон **Debian 12 standard amd64**. Если его нет в каталоге вашего узла, используйте заранее полученный официальный шаблон либо отдельно проверьте связку на выбранной новой версии Debian.

Для каждого контейнера нажмите **Create CT**:

1. **General:** свободный CT ID, hostname из таблицы, **Unprivileged container** включён. Задайте root-пароль для консоли и добавьте свой публичный SSH-ключ.
2. **Template:** Debian 12 amd64.
3. **Disks:** выбранное хранилище, размер из таблицы.
4. **CPU / Memory:** значения из таблицы.
5. **Network:** ваш bridge, например `vmbr0`, статический IPv4 с префиксом и правильный gateway. Для IPv6 выберите нужную вам конфигурацию; не оставляйте случайный DHCPv6, если он не используется.
6. **DNS:** рабочий DNS вашей сети.
7. После создания в **Options → Features** включите **Nesting**. Он нужен для пространств имён сервисов `systemd`, а не для установки Docker. Остальные дополнительные Features для этой схемы не требуются.
8. В **Options → Start at boot** включите запуск. В **Start/Shutdown order** можно задать Byparr order `1`, TorrentMonitor order `2`; готовность API всё равно проверяется отдельно.
9. Запустите оба контейнера.

Настройка Nesting и различие привилегированных контейнеров описаны в [официальной документации Proxmox](https://github.com/proxmox/pve-docs/blob/master/pct.adoc#general-settings).

Команды ниже, помеченные «на узле Proxmox», выполняются в shell самого узла. Остальные Linux-команды выполняются внутри указанного контейнера от root.

Проверка на узле Proxmox:

```sh
pct list
pct config 210
pct config 211
```

Проверьте `unprivileged: 1`, `features: nesting=1`, адреса и ресурсы. Если Features содержит дополнительные уже нужные параметры, сохраняйте их при редактировании.

## 3 Подготовка Debian и SSH

Через **Console** каждого контейнера выполните:

```sh
apt-get update
apt-get upgrade -y
apt-get install -y --no-install-recommends ca-certificates curl unzip openssh-server nano
systemctl enable --now ssh
uname -m
ip -br address
ip route
curl --fail --silent --show-error https://api.ipify.org
```

Ожидается `x86_64`. Сравните внешний IP двух контейнеров. При разных адресах сначала согласуйте маршруты или прокси.

SSH предполагается по ключу, добавленному при создании CT. Если отдельного ключа нет, на рабочем Windows-компьютере можно создать его командой ниже. Выберите новый путь, если такой ключ уже существует:

```powershell
ssh-keygen -t ed25519 -f "$env:USERPROFILE\.ssh\tmon_proxmox"
Get-Content "$env:USERPROFILE\.ssh\tmon_proxmox.pub"
```

В Proxmox передаётся только содержимое `.pub`. Для уже созданного CT добавьте его через консоль в `/root/.ssh/authorized_keys`, задав каталогу права `700`, файлу `600`. Отключать защиту SSH ради копирования файлов не требуется.

## 4 Установочный комплект

На рабочей машине подготовлен архив:

```text
D:\PRJ-CLD\tmon\tmon-go\.tools\deployment\tmon-lxc.zip
```

В нём находятся:

- `tmon` — готовый Linux amd64 бинарник;
- `tmon.service` и `byparr.service`;
- `tmon.env.example` и `byparr.env.example`;
- эта инструкция, дополнительные инструкции Byparr, qBittorrent и мониторинга, `SHA256SUMS`.

Также включены инструкции Byparr и мониторинга. Реальный `.env`, база, cookies и скачанные торренты в архив не входят. Для обновления бинарника сначала выполните в Debian WSL `sh scripts/build.sh`, затем запустите из PowerShell:

```powershell
& "D:\PRJ-CLD\tmon\tmon-go\scripts\package-lxc.ps1"
```

Текущий архив является снимком текущей сборки, а не автоматически обновляемой ссылкой.

Скопируйте архив на оба контейнера из PowerShell Windows, заменив IP и при необходимости путь ключа:

```powershell
scp -i "$env:USERPROFILE\.ssh\tmon_proxmox" "D:\PRJ-CLD\tmon\tmon-go\.tools\deployment\tmon-lxc.zip" root@192.168.1.210:/root/tmon-lxc.zip
scp -i "$env:USERPROFILE\.ssh\tmon_proxmox" "D:\PRJ-CLD\tmon\tmon-go\.tools\deployment\tmon-lxc.zip" root@192.168.1.211:/root/tmon-lxc.zip
```

В каждом контейнере:

```sh
install -d -m 700 /root/tmon-deploy
unzip /root/tmon-lxc.zip -d /root/tmon-deploy
cd /root/tmon-deploy
sha256sum -c SHA256SUMS
```

Для каждого файла ожидается `OK`.

## 5 Установка Byparr в CT 211

Начинайте с Byparr. Эти команды выполняются внутри CT 211 от root.

```sh
apt-get install -y --no-install-recommends git python3-venv
useradd --system --create-home --home-dir /var/lib/byparr --shell /usr/sbin/nologin byparr
install -d -m 700 /etc/byparr
install -d -o byparr -g byparr -m 755 /var/cache/byparr /opt/byparr-python

# uv установлен отдельно от системного Python.
python3 -m venv /opt/byparr-tools
/opt/byparr-tools/bin/pip --disable-pip-version-check install 'uv==0.13.10'

git clone --depth 1 --branch v3.1.1 https://github.com/ThePhaseless/Byparr.git /opt/byparr
git -C /opt/byparr rev-parse HEAD
```

Ожидаемый commit:

```text
b041dd2998110fc61789ae65e2506bd5b79edba5
```

Перед продолжением сверьте его. Далее:

```sh
chown -R byparr:byparr /opt/byparr
cd /opt/byparr

runuser -u byparr -- env HOME=/var/lib/byparr XDG_CACHE_HOME=/var/cache/byparr \
  UV_PYTHON_INSTALL_DIR=/opt/byparr-python UV_CACHE_DIR=/var/cache/byparr/uv \
  UV_LINK_MODE=copy /opt/byparr-tools/bin/uv sync --frozen --no-dev

# Системные библиотеки браузера устанавливаются от root.
/opt/byparr/.venv/bin/playwright install-deps firefox

# Сам браузер загружается в кеш пользователя сервиса.
runuser -u byparr -- env HOME=/var/lib/byparr XDG_CACHE_HOME=/var/cache/byparr \
  /opt/byparr/.venv/bin/python -m invisible_playwright fetch

install -m 600 /root/tmon-deploy/byparr.env.example /etc/byparr/byparr.env
install -m 644 /root/tmon-deploy/byparr.service /etc/systemd/system/byparr.service
nano /etc/byparr/byparr.env
```

Минимальное содержимое:

```ini
HOST=0.0.0.0
PORT=8191
VERSION=3.1.1
```

Оставьте автоматический выбор языка и часового пояса браузера, если для них нет отдельного требования: Byparr определяет их по адресу выхода. При использовании прокси добавьте его настройки; они должны соответствовать маршруту TorrentMonitor. Настройки версии и установки основаны на [проверенном релизе Byparr](https://github.com/ThePhaseless/Byparr/tree/v3.1.1).

Запустите сервис:

```sh
systemctl daemon-reload
systemctl enable --now byparr
systemctl status byparr --no-pager
journalctl -u byparr -n 40 --no-pager
curl --fail --max-time 10 --output /dev/null --write-out '%{http_code}\n' http://127.0.0.1:8191/docs
```

Ожидается HTTP `200`. При первом запуске сервис загружает GeoIP-данные до открытия порта; дождитесь сообщения `Application startup complete`. Статус `active` сам по себе не подтверждает готовность HTTP API. `/health` запускает дополнительную браузерную проверку внешнего сайта; для проверки открытого порта достаточно `/docs`.

## 6 Общая память браузера

В CT 211 проверьте:

```sh
df -h /dev/shm
```

Для начала испытаний предусмотрите не менее 512 МБ, предпочтительно 1 ГБ. Это верхняя граница tmpfs, а не заранее занятая память; фактическое использование входит в память контейнера.

Если `/dev/shm` слишком мал и требуется увеличить его, остановите CT 211 через Proxmox. На узле откройте `/etc/pve/lxc/211.conf` и добавьте одну запись, предварительно проверив отсутствие другой пользовательской записи для `dev/shm`:

```text
lxc.mount.entry: tmpfs dev/shm tmpfs rw,nosuid,nodev,create=dir,size=1G,mode=1777 0 0
```

Запустите контейнер и повторите `df -h /dev/shm`. Синтаксис относительной точки монтирования и `create=dir` описан в [документации LXC](https://linuxcontainers.org/lxc/manpages/man5/lxc.container.conf.5.html). Изменение выполняется в конфигурации конкретного CT, а не в `/dev/shm` узла Proxmox.

## 7 Установка TorrentMonitor в CT 210

После первого запуска подключения, прокси и расписание можно редактировать в панели без перезапуска. Они сохраняются в `/var/lib/tmon/settings.json` с правами `0600` и имеют приоритет над окружением. Адрес панели, пароль `admin`, ключ мониторинга и каталог данных остаются в окружении. Подробнее, включая обновление существующего CT 110, — [SETTINGS.md](SETTINGS.md).

Внутри CT 210 от root:

```sh
useradd --system --create-home --home-dir /var/lib/tmon --shell /usr/sbin/nologin tmon
install -d -m 755 /opt/tmon
install -d -m 700 /etc/tmon
install -d -o tmon -g tmon -m 700 /var/lib/tmon

install -m 755 /root/tmon-deploy/tmon /opt/tmon/tmon
install -m 600 /root/tmon-deploy/tmon.env.example /etc/tmon/tmon.env
install -m 644 /root/tmon-deploy/tmon.service /etc/systemd/system/tmon.service
nano /etc/tmon/tmon.env
```

Заполните значения в кавычках. Адреса относятся к вашей сети, секреты задаются самостоятельно:

```ini
TMON_ADDR=0.0.0.0:8080
TMON_PASSWORD="ВАШ_ПАРОЛЬ_ПАНЕЛИ"
TMON_MONITORING_TOKEN="ВАШ_ОТДЕЛЬНЫЙ_КЛЮЧ_МОНИТОРИНГА"
TMON_DATA=/var/lib/tmon
TMON_INTERVAL=30m
TMON_EMBEDDED_BROWSER=false
TMON_BYPARR_URL=http://192.168.1.211:8191
TMON_BYPARR_TIMEOUT=120s
TMON_BROWSER=""
TMON_PROXY=""
RUTRACKER_LOGIN="ВАШ_ЛОГИН"
RUTRACKER_PASSWORD="ВАШ_ПАРОЛЬ"
TELEGRAM_BOT_TOKEN="ВАШ_ТОКЕН_БОТА"
TELEGRAM_CHAT_ID="ВАШ_ЧИСЛОВОЙ_CHAT_ID"
TELEGRAM_THREAD_ID=""
```

Для личного чата используйте уже определённый числовой `chat_id`, а не личный `@username`. Поле `TELEGRAM_THREAD_ID` заполняется только при отправке в конкретную тему группы. Можно перенести четыре значения RuTracker и Telegram из локального `.env` через редактор. В контейнере Byparr эти секреты не нужны.

Пароль панели обязателен для адреса `0.0.0.0`. Произвольный ключ мониторинга можно создать в консоли контейнера командой `openssl rand -hex 32`; при отсутствии OpenSSL сначала установите пакет `openssl`. Файл окружения читает systemd; вручную выполнять `source` не требуется.

Проверьте доступность Byparr из CT 210 и запустите приложение:

```sh
curl --fail --max-time 10 --output /dev/null --write-out '%{http_code}\n' http://192.168.1.211:8191/docs
systemctl daemon-reload
systemctl enable --now tmon
systemctl status tmon --no-pager
journalctl -u tmon -n 30 --no-pager
```

Откройте `http://192.168.1.210:8080`. Логин — `admin`, пароль — `TMON_PASSWORD`. Для доступа через недоверенную сеть используйте HTTPS на обратном прокси или VPN.

## 8 Сетевой экран

Для прямой передачи в qBittorrent заполните его адрес и учётные данные в `/etc/tmon/tmon.env` по [инструкции qBittorrent](QBITTORRENT.md). Из LXC нужен LAN-адрес клиента, а не localhost или шлюз WSL. Общая файловая папка не требуется.

Правила ниже относятся к контейнерам, а не к управлению самим узлом Proxmox.

| Контейнер | Входящий TCP | Разрешённый источник |
|---|---|---|
| tmon | 22 | Административный компьютер или сеть управления |
| tmon | 8080 | Рабочие компьютеры и сервер Zabbix |
| byparr | 22 | Административный компьютер или сеть управления |
| byparr | 8191 | IP контейнера tmon; при необходимости администратор и мониторинг |

В Proxmox включите firewall для сетевого интерфейса CT и на уровне CT. Сначала добавьте разрешающие правила, затем установите политику входящих соединений `DROP`; исходящие для начальной настройки оставьте `ACCEPT`. Убедитесь, что firewall действительно включён в действующей конфигурации узла/Datacenter; изменение глобальной политики узла выполняется с учётом существующих правил управления. Разделение правил по зонам описано в [документации Proxmox Firewall](https://github.com/proxmox/pve-docs/blob/master/pve-firewall.adoc).

Порт Byparr 8191 не публикуется через интернет. Проверенный `/v1` не имеет отдельной авторизации, а `OWUI_API_KEY` защищает другой адрес `/load`.

## 9 Приёмка

1. В обоих CT сервисы имеют `systemctl is-active` = `active` и `is-enabled` = `enabled`.
2. Из CT 210 `/docs` Byparr отвечает HTTP `200`.
3. В панели TorrentMonitor: учётные данные заданы, адрес Byparr задан, встроенный браузер выключен.
4. Добавьте тему `https://rutracker.org/forum/viewtopic.php?t=6942280` и дождитесь завершения проверки.
5. Убедитесь, что нет ошибки, отображается название, доступен для скачивания корректный `.torrent`. В WSL исходный файл был 17 950 байт; после обновления раздачи размер может измениться.
6. Повторите проверку: при неизменной дате раздачи новый файл и повторное уведомление об обновлении не создаются.
7. Для явной проверки доставки нажмите **Настройки → Telegram → Отправить тестовое сообщение**. Убедитесь, что сообщение пришло, а очередь уменьшилась.
8. Перезагрузите контейнеры и проверьте автозапуск, список тем и повторную проверку. Первую проверку после запуска можно запустить кнопкой **Проверить**, не дожидаясь расписания.

Добавление темы при настроенном Telegram включает обычные уведомления приложения. Тест в WSL ранее выполнялся в отдельной базе и не переносил тему автоматически в рабочий список.

## 10 Zabbix

Основной адрес — `http://192.168.1.210:8080/api/monitoring`, заголовок `Authorization: Bearer ВАШ_КЛЮЧ_МОНИТОРИНГА`. Проверка состояния — `/healthz`. Ключ даёт только чтение этих адресов.

Готовая схема HTTP agent и зависимых элементов находится в [MONITORING.md](MONITORING.md). Для штатного режима ожидаются `byparr.configured=1`, `browser.enabled=0`, `browser.running=0`. Наличие адреса Byparr не является результатом проверки его доступности. Состояние второго LXC, его память и процесс Byparr мониторятся отдельно.

## 11 Резервное копирование и перенос данных

В TorrentMonitor сохраняйте `/var/lib/tmon` и `/etc/tmon/tmon.env`. Для согласованной файловой копии сначала остановите `tmon`, скопируйте весь каталог с SQLite и `.torrent`, затем запустите сервис. Резервные копии содержат настройки и токены.

Если переносится текущая тестовая установка, её рабочая база находится в `D:\PRJ-CLD\tmon\tmon-go\data`. Приёмочная база `.tools/live-check` отдельная: она не является рабочим списком. Для новой чистой установки перенос базы не нужен. При переносе остановите исходный процесс перед копированием и назначьте файлам в новом `/var/lib/tmon` владельца `tmon:tmon`.

В Proxmox настройте **Datacenter → Backup** для обоих CT. Пример ручной резервной копии на узле, с заменой имени backup-хранилища:

```sh
vzdump 210 211 --storage BACKUP_STORAGE --mode stop --compress zstd
```

Режим `stop` предполагает временную остановку контейнеров. Восстановление выполняйте в свободный CT ID и проверьте адреса перед запуском, чтобы не получить дублирующий IP. Виды хранилищ и режимы описаны в [документации vzdump](https://github.com/proxmox/pve-docs/blob/master/vzdump.adoc).

## 12 Диагностика

| Симптом | Проверка |
|---|---|
| Сервис завершается с `226/NAMESPACE` | Проверьте Nesting у CT и журнал systemd; наши unit-файлы используют изоляцию mount namespace |
| Byparr active, но 8191 ещё закрыт | Дождитесь завершения загрузки GeoIP, смотрите `journalctl -u byparr` |
| Ошибка запуска браузера | Проверьте установку `playwright install-deps firefox`, загрузку браузера, владельца кеша и `/dev/shm` |
| `203/EXEC` | Проверьте путь `.venv/bin/python` или `/opt/tmon/tmon`, права и архитектуру бинарника |
| Tmon не подключается к Byparr | Используйте IP второго CT, а не `127.0.0.1`; проверьте `/docs` из первого CT и firewall |
| Cloudflare отклоняет повторный запрос | Сравните внешний IP, маршруты и прокси; проверьте журнал Byparr и актуальность сессии |
| Нет Telegram | Проверьте очередь и ошибку в панели, токен, числовой chat ID и доступ бота к чату |
| `401` в панели | Логин `admin`, пароль из `TMON_PASSWORD` |

Изменения `/etc/tmon/tmon.env` применяются через `systemctl restart tmon`, изменения `/etc/byparr/byparr.env` — через `systemctl restart byparr`. Для изменения unit-файла дополнительно нужен `systemctl daemon-reload`.
