# Как воспроизводятся отказы конвейера

`compose.fault.test.yaml` подключается только к изолированному Compose-проекту.
В нём API, relay и worker получают общий тестовый каталог. Реализация атомарно
переименовывает `POINT.arm` в `POINT.used`, записывает идентификатор в `POINT.hit`
и ждёт `POINT.release` или своего дедлайна. Адаптер сверяет job ID с PostgreSQL
перед остановкой процесса. Job, версия и исходный upload остаются прежними.

| Имя сценария | Marker | Что проверяем |
| --- | --- | --- |
| `commit-before-publish` | `before_publish.hit` | Принятая job и единственная unsent запись outbox переживают SIGKILL relay. После запуска исходная job доходит до ready. |
| `publish-before-mark` | `after_publish.hit` | RabbitMQ подтвердил publish, а outbox ещё не помечен. Первый и повторный publish не создают два эффекта. Worker остановлен до обоих действий. |
| `object-before-ack` | `after_objects.hit` | Файлы уже в S3, а job ещё processing. SIGKILL worker оставляет lease. После его истечения новая попытка завершает ту же job. |
| `ready-before-ack` | `before_ack.hit` | Ready и варианты уже закоммичены. SIGKILL worker до ack проверяет повторную доставку без новой попытки. |
| `bounded-processing-timeout-and-prefetch` | `after_objects.hit` | Точку оставляем удержанной до дедлайна. Проверка требует `processing_timeout`, новую попытку, тот же job ID и фактический prefetch из RabbitMQ. |
| `retry-transient` | Изоляция только worker от S3 | RabbitMQ и PostgreSQL остаются доступны. Ожидаются retry в заданных пределах jitter, терминальный failed, явный replay после восстановления S3. |
| `fail-permanent` | Тестовая порча SHA синтетического staging | Worker видит mismatch, пишет failed за одну попытку. Тест восстанавливает SHA и проверяет replay через настоящую операторскую команду. Ранее принятый Message по тому же ключу остаётся доступен, новый POST с failed-вложением возвращает 409. |
| `mismatched-broker-envelope-DLQ` | Доставки с неверным job ID, attachment ID или pipeline version | RabbitMQ принимает и доставляет сообщения. Все три уходят в DLQ. Опубликованный результат остаётся прежним. |

Сценарий сохранности брокера останавливает worker, проверяет наличие доставки в
durable очереди, останавливает relay перед рестартом RabbitMQ и сверяет число
сообщений после запуска. Так relay не может скрыть утрату повторной публикацией.
Повтор идёт через настоящую очередь. S3 проверяется фактическим listing, а
PostgreSQL показывает опубликованное поколение, попытки, outbox и аудит replay.

## Интерфейс адаптера

`pipeline_action.py` использует текущую схему Compose и `/app/jobs` в
`attachment-cleanup`. Базовые переменные передаёт `acceptance.py`. Оператор
задаёт `ATTACHMENTS_TEST_FAULT_HOST_DIR`, содержащий `.attachments-test-project` с именем
изолированного проекта. Аргументы запускаются как argv:

- `reset`, `worker-stop`, `worker-start`, `relay-start`, `broker-restart`, `restart-apis`.
- `arm POINT`, `await POINT ATTACHMENT_ID`, `crash POINT ATTACHMENT_ID`. `await` возвращает
  JSON с точкой, attachment ID и job ID из маркера. `crash` считывает
  статус задания и посылает SIGKILL в пределах окна точки одним вызовом.
- `activate POINT ATTACHMENT_ID` и `clear POINT ATTACHMENT_ID` для retry/failed.
- `inspect ATTACHMENT_ID`, `worker-limits`, `drain`, `failed ATTACHMENT_ID`,
  `replay ATTACHMENT_ID`, `redeliver ATTACHMENT_ID`, `invalid-job ATTACHMENT_ID`.

Код 78 сообщает, что необходимый компонент ещё не подключён. Другой ненулевой
код показывает ошибку адаптера или невыполненное условие. Если сценарий остановлен
вручную, можно вызвать `reset` в том же контексте проекта. HTTP-клиенты и вывод
runner не сохраняют учётные данные.
