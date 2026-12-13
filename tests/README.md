# Проверки

`make check` проверяет структуру OpenAPI и синтаксис Python. Для полной схемы установите `requirements-dev.txt` в виртуальное окружение и выполните `make validate PYTHON=.venv/bin/python`. Для Go-тестов используйте `go test ./...`. Тесты, которым нужны PostgreSQL или Redis, сообщают, какую переменную окружения задать.

## Сквозные сценарии

[Запустите локальный стенд](../README.md#локальный-запуск) и передайте сертификат CA. Если HTTPS-порт изменён, задайте `BASE_URL`.

```sh
export CA_FILE="$PWD/secrets/ingress-tls/ca/ca.crt"
make test
make test-security
python3 tests/auth_contract.py --suite normal
```

Smoke проверяет регистрацию, вход, ACL, пагинацию, идемпотентность, загрузку изображения и содержимое thumbnail. `test-security` проверяет, что HTTPS принимает доверенный CA и отклоняет соединение без него. Каждый прогон создаёт синтетические записи.

## Сохранность и отказ реплики

На выделенном стенде:

```sh
make test-persistence ACTION_SCRIPT=scripts/restart.sh
make test-failover ACTION_SCRIPT=scripts/stop-one.sh
docker compose up -d --wait api
```

Проверка перезапуска повторно читает сообщение и вложение с прежним токеном. При отказе тест останавливает одну реплику, продолжает писать через HAProxy и повторяет запросы с неопределённым результатом с исходным `Idempotency-Key`. В конце он сверяет историю и ищет дубликаты.

## Нагрузка

```sh
mkdir -p artifacts
python3 tests/load.py --duration 30 --concurrency 4 --output artifacts/load.json
```

Генератор запускает следующий запрос после завершения предыдущего на том же клиенте. Отчёт показывает успешные RPS, ошибки и перцентили длительности успешных запросов при заданной конкуренции.

## Интеграционные наборы

- [Вложения, очередь и повторная доставка](integration/attachments/README.md)
- [Метрики, логи и трассировки](integration/observability/README.md)
- [Сервисная аутентификация и жизненный цикл сертификатов](integration/security/README.md)
