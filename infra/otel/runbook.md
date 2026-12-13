# Диагностика стенда

Команды рассчитаны на локальный стенд с синтетическими данными. Выполняйте
сценарии по одному. После остальных проверок запустите автоматическую приёмку
с тестовым Compose override по [инструкции](../../tests/integration/observability/README.md).

## Где смотреть

- [Dashboard Messenger](https://localhost:3007/d/mobile-backend-messenger) показывает историю
  HTTP, worker, очереди, пула, CPU/RAM и доступные логи.
- [Правила Prometheus](https://localhost:9097/alerts) показывают состояние каждого
  алерта. Переход `firing → inactive` означает, что условие сбросилось.
- В Grafana Explore выберите Loki. По ответу API и его `X-Request-Id` найдите
  запись `{service_name="messenger-api"} | json | request_id="<id>"`.
  В записи откройте поле `TraceID` или вставьте значение `trace_id` в поиск Tempo.
- В Tempo проверьте дочерние операции `postgres.query`, `postgres.acquire`
  и `s3.get`/`s3.put`. Для worker используйте
  `{service_name="messenger-worker"} | json | trace_id="<id>"` в Loki.

## PostgreSQL degradation

1. Создайте синтетического пользователя и получите сессию, пока БД отвечает.
2. В отдельном терминале откройте сессию
   `docker compose exec -it postgres psql -U messenger -d messenger`. Выполните:

   ```sql
   BEGIN;
   LOCK TABLE public.users IN ACCESS EXCLUSIVE MODE;
   ```

3. Не закрывая транзакцию, 45 секунд посылайте небольшим постоянным потоком
   авторизованные `GET /api/v1/users/me`. Проверьте `/health/ready` параллельно.
   Если LB доступен, запросы с ошибкой и здоровая readiness указывают на
   проблему внутри рабочего пути. `HighAPIErrorRate` должен стать `firing`.
4. Найдите по `X-Request-Id` структурный лог ответа и откройте трассу. Проверьте
   длительность и ошибку дочернего чтения `postgres.query` с операцией
   `GetUserByID`. CPU и pool gauges помогают отличить блокировку от насыщения.
5. В том же терминале PostgreSQL выполните `ROLLBACK;`. Продолжайте делать
   успешные запросы до опустошения 30-секундного окна и сброса алерта.

## Stopped worker

1. Выполните `docker compose stop worker`. Оставьте RabbitMQ, relay, DB и API
   включёнными.
2. Через публичный API загрузите три исправных небольших PNG в свой чат.
   Ожидайте `202 Accepted`, рост `messenger_queue_depth` и возраста самой
   старой задачи. Подождите, пока `GrowingQueueLag` станет `firing`.
3. В Tempo найдите producer. Пока worker остановлен, за producer для этих
   задач ещё нет consumer spans. Проверьте также состояние worker в Compose.
4. Выполните `docker compose start worker`. Убедитесь, что все три вложения
   стали `ready`, глубина и возраст вернулись к нулю, а алерт стал `inactive`.

## Остановка Loki

1. Запишите текущее значение `otelcol_exporter_send_failed_log_records_total`
   и `otelcol_exporter_enqueue_failed_log_records_total` для
   `exporter="otlphttp/loki"` в Prometheus. Отсутствующий счётчик до первой
   ошибки считайте нулём.
2. Выполните `docker compose stop loki`. Проверьте readiness, проведите серию
   синтетических записей и прочитайте их через API. Сохраните максимум
   `otelcol_exporter_queue_size`, вместимость
   `otelcol_exporter_queue_capacity` для Loki и
   `otelcol_process_memory_rss` за время опыта.
3. Выполните `docker compose start loki`. Дождитесь `/ready` на порту 3107.
   Отправьте новый рабочий запрос, найдите его в Loki по `X-Request-Id`.
   Сравните счётчики после обработки очереди и проверьте, что Collector
   сохранил тот же контейнер без рестарта. `send_failed` и `enqueue_failed`
   считают записи в разных точках, первая величина относится к уже принятым
   экспортёром пачкам, вторая к записям, которые экспортёр не принял.
