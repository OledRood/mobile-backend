# Проверки наблюдаемости

Набор читает метрики Prometheus, трассы Tempo, логи Loki и провижининг Grafana. Сценарии моделируют остановку worker или Loki, ошибку чтения PostgreSQL и повтор фонового задания после временной потери доступа к S3. JSONL сохраняет события сценария, выборки телеметрии и переходы алертов. [Контракт сигналов](../../../contracts/observability.md) · [Инструкция диагностики](../../../infra/otel/runbook.md)

Используйте выделенную копию проекта и пустые тома. Перед [первичным запуском](../../../README.md#локальный-запуск) задайте порты. Для OpenBao выберите отдельный `operator_file`.

```sh
export COMPOSE_PROJECT_NAME=mobile-backend-observability-test
export HTTPS_PORT=28106 OPENBAO_PORT=28206 POSTGRES_PORT=25496
export PROMETHEUS_PORT=29196 LOKI_PORT=23106 TEMPO_PORT=23206 GRAFANA_PORT=23006
```

Последнюю команду запуска выполните с override для тестовой сети S3:

```sh
docker compose -f compose.yaml -f tests/integration/observability/compose.storage-fault.test.yaml \
  up -d --build --wait

python3 tests/integration/observability/acceptance.py --project "$COMPOSE_PROJECT_NAME" --exercise \
  --compose-file compose.yaml --compose-file tests/integration/observability/compose.storage-fault.test.yaml \
  --output /tmp/observability-acceptance.jsonl
```

Набор использует локальные CA и сертификат роли оператора. При необходимости пути и конечные точки можно передать явно, их список доступен через `--help`. Флаг `--only` выбирает отдельные сценарии, например `provisioning`. Код 1 означает ошибку проверки, код 2 означает, что сценарию не хватило инфраструктуры.
