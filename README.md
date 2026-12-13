# Mobile Backend

Бэкенд мессенджера на Go. Пользователи создают групповые чаты, отправляют сообщения и изображения и читают историю через REST API. Проект вырос из курса по высоконагруженным приложениям.

## Что реализовано

- **Чаты и сообщения.** Курсорная пагинация, проверка членства и идемпотентная отправка через `Idempotency-Key`. PostgreSQL сохраняет сообщение и результат запроса в одной транзакции.
- **Асинхронная обработка изображений.** API сохраняет оригинал в приватном S3-хранилище и записывает задание в PostgreSQL. Relay передаёт задания из transactional outbox в RabbitMQ. Worker генерирует JPEG-превью, квадратный crop и WebP, повторяет временно неудачные попытки и обрабатывает повторную доставку идемпотентно.
- **Реплики и защита.** HAProxy распределяет запросы между двумя репликами Go API. Redis хранит сессии и общие лимиты входа, Argon2id хеширует пароли. mTLS подтверждает идентичность сервисов, OpenBao выдаёт каждой роли её рабочие секреты.
- **Наблюдаемость.** OpenTelemetry связывает загрузку изображения и фоновую обработку в одной трассе. Prometheus собирает метрики, Loki хранит логи, Tempo хранит трассы. Дашборд Grafana поставляется вместе со стендом.

```mermaid
flowchart LR
    Client["Клиент"] -->|HTTPS| LB["HAProxy"]
    LB -->|mTLS| API["Go API × 2"]
    API --> PG[("PostgreSQL")]
    API --> Redis[("Redis")]
    API --> S3[("RustFS / S3")]
    PG -->|Outbox| Relay["Relay"]
    Relay --> MQ["RabbitMQ"]
    MQ --> Worker["Image worker"]
    Worker --> PG
    Worker --> S3
```

[OpenAPI](contracts/openapi.json) · [Примеры HTTP-запросов](examples/requests.http) · [Состояния вложений](contracts/attachment-states.md) · [Матрица доверия](contracts/trust-matrix.md)

## Локальный запуск

Нужны Docker с Compose v2, Python 3.11+ и OpenSSL 1.1.1+. Из корня репозитория запустите первичную настройку. Операторский файл хранит ключи распечатки и создаётся за пределами репозитория.

```sh
./scripts/init-local.sh
docker compose up -d openbao

operator_dir="$HOME/.local/state/mobile-backend-operator"
mkdir -p -m 700 "$operator_dir"
operator_file="$operator_dir/openbao.json"
python3 scripts/openbao.py init --operator-file "$operator_file"
python3 scripts/openbao.py unseal --operator-file "$operator_file"
python3 scripts/openbao.py provision --operator-file "$operator_file"

docker compose up -d --build --wait --wait-timeout 240
curl --cacert secrets/ingress-tls/ca/ca.crt https://localhost:8443/health/ready
```

API доступен на `https://localhost:8443`. Grafana доступна на `https://localhost:3007`. Вход в Grafana использует логин `admin`, пароль из `secrets/grafana_admin_password` и [внутренний CA](infra/README.md#tls-для-сервисов-и-телеметрии). Порты Compose задаются в `.env`. Для скриптов при нестандартных портах экспортируйте `OPENBAO_PORT` и передайте `BASE_URL` в тесты. После перезапуска самого OpenBao выполните `unseal`. [Управление OpenBao](infra/openbao/README.md) · [Инфраструктура](infra/README.md)

Compose разворачивает стенд на одном хосте. Репликация покрывает отказ экземпляра API. PostgreSQL, брокер и сам балансировщик запущены в одном экземпляре.

## Проверки

```sh
go test ./...
make check
make test test-security CA_FILE=secrets/ingress-tls/ca/ca.crt
```

Команды `go test` используют версию из `go.mod`. Сквозные проверки требуют работающий Compose-стенд. [Проверки сохранности, отказа реплики и нагрузки](tests/README.md)
