# Матрица доверия

Сервисы проверяют CA и имя сервера. Там, где используется mTLS, принимающая сторона дополнительно проверяет клиентскую identity.

| Связь | Конфигурация и проверки |
| --- | --- |
| Клиент → ingress/LB | `https://localhost:8443`, TLS ≥ 1.2, SAN `localhost` / `127.0.0.1`. Локальный CA на 365 дней, сертификат LB на 90 дней. `make test` и `make test-security` с `CA_FILE=secrets/ingress-tls/ca/ca.crt`. [Проверка неверного имени](../infra/README.md#внешний-https). |
| LB → API (все реплики) | `api:8080`, TLS ≥ 1.2, отдельный внутренний CA на 365 дней, сертификаты на 90 дней. HAProxy проверяет CA и имя `api`. API требует клиентский сертификат с точным DNS SAN `lb` и назначением `clientAuth`. `sh tests/integration/security/mtls.sh`. [Порты готовности](../infra/README.md#mtls-между-haproxy-и-api). |
| API/worker → PostgreSQL | `postgres:5432`, SAN `postgres`, backend CA, SCRAM и роли `messenger_api` / `messenger_worker`. `dependencies_tls.sh` проверяет TLS и ACL, `openbao_lifecycle.py` проверяет смену пароля API. |
| API/worker → S3 | `https://s3:9000`, SAN `s3`, backend CA, отдельные ключи API/worker/maintenance. API пишет в `staging/`, worker пишет в `results/`. `make test` загружает и скачивает вложение. `dependencies_tls.sh` проверяет запрет записи worker в `staging/`, CA и SAN. |
| Relay/worker → RabbitMQ | `amqps://rabbitmq:5671/messenger`, SAN `rabbitmq`, backend CA. Клиенты предъявляют сертификаты отдельного broker CA, SASL EXTERNAL сопоставляет точный DNS SAN с ролями `broker-relay` и `broker-worker`. API передаёт событие через PostgreSQL outbox. `make test` и `sh tests/integration/security/broker_mtls.sh`. |
| API/worker/relay → Collector | `https://otel-collector:4318`, SAN `otel-collector`, backend CA. Прокси требует сертификат от отдельного CA для ingest и точный DNS SAN `otel-api`, `otel-worker` или `otel-relay`. Он передаёт подтверждённое имя в `service.name`. Получатель OTLP привязан к общему loopback. Leaf выдаётся на 24 часа, экспортёры перечитывают его при TLS-соединении. `otel_mtls.sh`, `otel_rotation.sh`, [жизненный цикл PKI](../infra/otel/pki.md). |
| Collector → telemetry backends | Loki `3100` и Tempo OTLP `4318` используют mTLS. Prometheus собирает метрики Collector по HTTPS на `9464` и `9888`. `sh tests/integration/security/dependencies_tls.sh`. |
| Grafana → data sources | mTLS с клиентским сертификатом `grafana-query` и проверкой серверных имён `prometheus`, `loki`, `tempo`. `sh tests/integration/security/dependencies_tls.sh`. |
| API/worker/relay/cleanup → OpenBao | `https://openbao:8200`, SAN `openbao`, внутренний CA. AppRole с SecretID на 24 часа и токеном максимум на 5 минут. Чтение только своего KV-пути. `openbao_access.py` и `openbao_lifecycle.py`. |
| Оператор → OpenBao/Grafana/S3 admin | OpenBao на `https://localhost:18200` с проверкой CA, операторский файл остаётся на хосте. Grafana использует локальный HTTPS с логином, S3 bootstrap подключается по HTTPS с операторским ключом. [Bootstrap OpenBao](../infra/openbao/README.md). |
| API → Redis | `redis:6379`, SAN `redis`, backend CA, ACL `messenger` для `session:*` / `login:*`. `sh tests/integration/security/dependencies_tls.sh`. |
| Replication/кластерные каналы | N/A для межузлового трафика. У OpenBao один узел с локальным Raft на постоянном томе. Его кластерный порт `8201` не опубликован. В стенде проверяется отказ API-реплики. |

## Локальные соединения и bootstrap

- Проверка Docker для API обращается к `127.0.0.1:8081/health/ready` внутри контейнера. HAProxy проверяет готовность по mTLS на `api:8080`. Тест `tests/integration/security/mtls.sh` проверяет, что внешний доступ к локальному порту готовности закрыт.
- Prometheus получает оба набора метрик Collector через HTTPS. HTTP-порт внутренней телеметрии `8888` и приёмник OTLP `4319` слушают loopback в сетевом пространстве Collector и его прокси. Скрипт `tests/integration/security/otel_mtls.sh` проверяет изоляцию приёмника.
- Собственные gRPC-порты Loki и Tempo на `9095` привязаны к loopback каждого контейнера. `telemetry_tls.sh` проверяет отказ из сети и TLS на рабочих портах.
- Мигратор и настройка ролей подключаются к PostgreSQL с `verify-full`. S3 bootstrap идёт по HTTPS с операторским ключом. Файлы распечатки и root token OpenBao остаются на стороне оператора.

Оператор выпускает сертификаты и хранит ключи и данные распечатки. Подробности описаны в [инструкции OpenBao](../infra/openbao/README.md) и [документации PKI](../infra/otel/pki.md).
