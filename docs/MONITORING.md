# Мониторинг TorrentMonitor через Zabbix

Приложение отдаёт числовую статистику в JSON по адресу `GET /api/monitoring` и проверку доступности `GET /healthz`. Zabbix может опрашивать их через HTTP agent без отдельного экспортера. Один основной элемент получает JSON, зависимые элементы извлекают значения через JSONPath. Такая схема описана в документации [HTTP agent](https://www.zabbix.com/documentation/current/en/manual/config/items/itemtypes/http) и [зависимых элементов](https://www.zabbix.com/documentation/current/en/manual/config/items/itemtypes/dependent_items).

## Доступ

В файле окружения задайте отдельный случайный ключ:

```ini
TMON_MONITORING_TOKEN="ВАШ_ОТДЕЛЬНЫЙ_КЛЮЧ"
```

После перезапуска запросы к двум адресам могут использовать заголовок `Authorization: Bearer ВАШ_ОТДЕЛЬНЫЙ_КЛЮЧ`. Ключ даёт только чтение статистики и состояния; он не позволяет читать список тем, управлять ими или отправлять Telegram. Административная Basic Auth также работает. Если ключ и пароль не заданы, адреса доступны на локальном интерфейсе, как остальная панель. Для сетевого подключения по-прежнему нужен `TMON_PASSWORD`; ключ мониторинга не заменяет пароль панели. Через недоверенную сеть используйте HTTPS.

```sh
# TMON_MONITORING_TOKEN уже загружен из локального файла окружения.
curl --fail -H "Authorization: Bearer $TMON_MONITORING_TOKEN" \
  http://127.0.0.1:8080/api/monitoring
```

Адреса не возвращают названия тем, ссылки на раздачи, тексты уведомлений, учётные данные и ключи. Опрос не запускает проверку RuTracker, не открывает браузер и не обращается к Telegram.

## Контракт JSON

`schema_version=1`. Все перечисленные поля присутствуют даже до первой проверки. Счётчики и состояния числовые; Unix-время задаётся в секундах UTC, `0` означает, что событие ещё не наблюдалось. Снимок SQLite согласован в одной транзакции. При недоступности хранилища возвращается HTTP `503`, при успехе — `200`.

| JSONPath | Смысл |
|---|---|
| `$.schema_version` | Версия контракта |
| `$.timestamp` | Время формирования снимка |
| `$.service.up` | Приложение отвечает, `1` |
| `$.service.started_unix` | Запуск текущего процесса |
| `$.service.uptime_seconds` | Время работы текущего процесса |
| `$.database.up` | SQLite доступна, `1` |
| `$.scheduler.running` | Сейчас идёт проверка, `0/1` |
| `$.scheduler.interval_seconds` | Настроенный период проверки |
| `$.scheduler.runs_total` | Число начатых циклов проверки |
| `$.scheduler.failed_runs_total` | Циклы с ошибками или отменой |
| `$.scheduler.last_started_unix` | Начало последнего цикла |
| `$.scheduler.last_finished_unix` | Завершение последнего цикла, включая отменённый |
| `$.scheduler.last_success_unix` | Последний завершённый цикл, в котором проверена хотя бы одна тема и не было ошибок |
| `$.scheduler.last_duration_seconds` | Длительность последнего завершённого цикла, дробные секунды |
| `$.scheduler.last_topics` | Число попыток проверки тем в последнем завершённом цикле |
| `$.scheduler.last_errors` | Число ошибок тем или хранилища в последнем завершённом цикле; отмена дополнительно отражается в `failed_runs_total` |
| `$.topics.total` | Всего тем |
| `$.topics.active` | Темы без паузы |
| `$.topics.paused` | Темы на паузе |
| `$.topics.errors` | Темы с последней ошибкой, включая паузу |
| `$.topics.active_errors` | Активные темы с ошибкой |
| `$.topics.unchecked` | Активные темы без завершённой попытки проверки |
| `$.topics.stale` | Активные темы, последняя завершённая попытка которых старше двух периодов проверки |
| `$.tracker.checks_total` | Завершённые и сохранённые результаты проверок тем |
| `$.tracker.errors_total` | Ошибочные результаты проверок тем, включая повторяющиеся |
| `$.tracker.downloads_total` | Сохранённые версии торрентов, включая исходную |
| `$.tracker.last_success_unix` | Последняя успешная проверка любой темы, даже без обновления торрента |
| `$.telegram.enabled` | Заданы токен и получатель, `0/1`; это не проверка доставки |
| `$.telegram.pending` | Сообщения в очереди |
| `$.telegram.retrying` | Сообщения с хотя бы одной неудачной попыткой, подмножество `pending` |
| `$.telegram.sent_total` | Сообщения, для которых API Telegram подтвердил отправку |
| `$.telegram.errors_total` | Неудачные попытки отправки |
| `$.telegram.last_sent_unix` | Последняя подтверждённая отправка |
| `$.telegram.last_attempt_unix` | Последняя завершённая попытка отправки |
| `$.browser.enabled` | Экспериментальный встроенный браузер включён, `0/1`; по умолчанию `0` |
| `$.browser.available` | Встроенный режим включён и исполняемый файл Chromium найден, `0/1` |
| `$.browser.running` | Браузер запущен модулем приложения, `0/1`; не гарантия прохождения защиты |
| `$.byparr.configured` | Задан адрес внешнего Byparr, `0/1`; не проверка доступности или успешного прохождения защиты |
| `$.qbittorrent.enabled` | Задан клиент qBittorrent, `0/1` |
| `$.qbittorrent.pending` | Ожидающие задания передачи торрентов |
| `$.qbittorrent.retrying` | Задания с неудачными попытками, подмножество pending |
| `$.qbittorrent.confirmed_total` | Подтверждённые передачи, включая уже существующие торренты |
| `$.qbittorrent.already_present_total` | Подтверждения уже существующих торрентов без повторной загрузки |
| `$.qbittorrent.errors_total` | Неудачные попытки передачи в клиент |
| `$.qbittorrent.last_attempt_unix` | Последняя завершённая попытка передачи |
| `$.qbittorrent.last_success_unix` | Последнее подтверждение наличия торрента в клиенте |
| `$.runtime.goroutines` | Число Go goroutines |
| `$.runtime.heap_alloc_bytes` | Занятая Go-куча в байтах; не вся память процесса и не память Chromium |

Накопительные счётчики и последние результаты сохраняются в SQLite и продолжаются после перезапуска. Они начинают отсчёт с установки этой версии; более ранние события не пересчитываются. При восстановлении старой резервной копии значения могут уменьшиться. Uptime и признаки запущенных процессов относятся к текущему процессу.

`topics.stale` оценивает давность попытки, а не успеха: регулярно проверяемая тема с ошибкой попадёт в `active_errors`, но может не попасть в `stale`. `unchecked` учитывается отдельно. При отсутствии активных тем нулевой `scheduler.last_success_unix` не является неисправностью. История графиков хранится в Zabbix; приложение отдаёт текущий снимок и счётчики.

`GET /healthz` возвращает `{"up":1,"database_up":1}` при доступном SQLite. При недоступности базы — `503` и нулевые значения. Это проверка приложения и БД; для проверки планировщика используйте метрики времени и состояния тем.

## Пример настройки Zabbix

Создайте узел или шаблон и два макроса:

- `{$TMON.URL}` — адрес приложения, например `http://192.168.1.50:8080`, без завершающего `/`.
- `{$TMON.TOKEN}` — ключ мониторинга; тип макроса **Secret text**.

Создайте основной элемент:

| Поле | Значение |
|---|---|
| Name | TorrentMonitor JSON |
| Type | HTTP agent |
| Key | `tmon.monitoring` |
| URL | `{$TMON.URL}/api/monitoring` |
| Request type | GET |
| Headers | `Authorization: Bearer {$TMON.TOKEN}` |
| Required status codes | `200` |
| Type of information | Text |
| Update interval | `60s` |
| Timeout | `5s` |
| History | По потребности, например `1d` |

Для каждого нужного поля добавьте элемент типа **Dependent item**, выберите `tmon.monitoring` как основной и настройте шаг предобработки **JSONPath**. Например:

| Key | JSONPath | Тип значения | Единицы |
|---|---|---|---|
| `tmon.uptime` | `$.service.uptime_seconds` | Numeric unsigned | `s` |
| `tmon.topics.active` | `$.topics.active` | Numeric unsigned | |
| `tmon.topics.errors` | `$.topics.active_errors` | Numeric unsigned | |
| `tmon.topics.stale` | `$.topics.stale` | Numeric unsigned | |
| `tmon.topics.unchecked` | `$.topics.unchecked` | Numeric unsigned | |
| `tmon.check.running` | `$.scheduler.running` | Numeric unsigned | |
| `tmon.check.last_finished` | `$.scheduler.last_finished_unix` | Numeric unsigned | `unixtime` |
| `tmon.check.duration` | `$.scheduler.last_duration_seconds` | Numeric float | `s` |
| `tmon.tracker.downloads` | `$.tracker.downloads_total` | Numeric unsigned | |
| `tmon.telegram.queue` | `$.telegram.pending` | Numeric unsigned | |
| `tmon.telegram.retrying` | `$.telegram.retrying` | Numeric unsigned | |
| `tmon.telegram.sent` | `$.telegram.sent_total` | Numeric unsigned | |
| `tmon.telegram.errors` | `$.telegram.errors_total` | Numeric unsigned | |
| `tmon.browser.available` | `$.browser.available` | Numeric unsigned | |
| `tmon.go.heap` | `$.runtime.heap_alloc_bytes` | Numeric unsigned | `B` |

Исходные накопительные счётчики можно хранить напрямую; для скорости отправок и ошибок применяйте предобработку **Change per second** после JSONPath. Официальные варианты предобработки описаны в [документации Zabbix](https://www.zabbix.com/documentation/current/en/manual/config/items/preprocessing).

### Рекомендуемые условия оповещения

- Нет данных основного элемента 3 минуты: `nodata(/ИМЯ_УЗЛА/tmon.monitoring,3m)=1`.
- Активные темы с ошибками на протяжении 10 минут: `min(/ИМЯ_УЗЛА/tmon.topics.errors,10m)>0`.
- Очередь повторных отправок не исчезает 10 минут: `min(/ИМЯ_УЗЛА/tmon.telegram.retrying,10m)>0`.
- Есть просроченные проверки: `last(/ИМЯ_УЗЛА/tmon.topics.stale)>0`.
- Для стандартного режима собирайте `$.byparr.configured`. Нулевой `browser.available` при отключённом встроенном режиме ожидаем и не должен вызывать тревогу. Состояние отдельного сервиса Byparr и его LXC мониторьте отдельным узлом.

Пороги — исходные настройки, их нужно согласовать с периодом проверки, количеством тем и скоростью трекера. Для `unchecked` полезна выдержка не меньше двух периодов проверки. Факт отсутствия ответа определяйте по `nodata`: если приложение остановилось, оно не сможет вернуть `service.up=0`.

Для CPU, RSS-памяти всех процессов, свободного диска и состояния LXC используйте системные шаблоны Zabbix и мониторинг Proxmox. Go-куча не заменяет эти показатели.

## Проверка реализации

Автотесты проверяют числовой контракт, состояние тем, отсутствие чувствительных данных, сохранение счётчиков после повторного открытия БД, отказ SQLite, нулевые значения до первой проверки и ограничения ключа только чтением. Проверка импорта или работы в конкретной установленной версии Zabbix пока не выполнялась; выше приведена настройка через интерфейс, а не файл импорта шаблона.
