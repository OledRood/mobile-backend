# Интеграционные тесты вложений

Набор проверяет идемпотентность и доступ через несколько реплик, сохранность данных при рестарте, фоновые задания и восстановление после повторной доставки. [Сценарии отказа](FAULT-HOOKS.md) · [Версионирование обработки](VERSIONED.md)

Запускайте проверки из отдельной копии репозитория. Подготовьте пустые тома и новые локальные секреты по [инструкции запуска](../../../README.md#локальный-запуск). Перед выполнением инструкции задайте окружение:

```sh
export COMPOSE_PROJECT_NAME=mobile-backend-attachments-test
export HTTPS_PORT=18085 OPENBAO_PORT=28085 POSTGRES_PORT=25485
export GRAFANA_PORT=23085 PROMETHEUS_PORT=29085 LOKI_PORT=23185 TEMPO_PORT=23285
export ATTACHMENTS_TEST_FAULT_HOST_DIR="$(mktemp -d)"
printf '%s\n' "$COMPOSE_PROJECT_NAME" > "$ATTACHMENTS_TEST_FAULT_HOST_DIR/.attachments-test-project"
chmod 777 "$ATTACHMENTS_TEST_FAULT_HOST_DIR"
```

При первом запуске OpenBao укажите отдельный `operator_file`. В последней команде запуска добавьте оба Compose override, чтобы подключить тестовую сеть и каталог с маркерами.

```sh
export CA_FILE="$PWD/secrets/ingress-tls/ca/ca.crt"
docker compose -f compose.yaml \
  -f tests/integration/attachments/compose.readiness.test.yaml \
  -f tests/integration/attachments/compose.fault.test.yaml up -d --build --wait

python3 tests/integration/attachments/acceptance.py --scenario pipeline-http \
  --base-url "https://localhost:$HTTPS_PORT" --project "$COMPOSE_PROJECT_NAME" --exercise \
  --compose-file compose.yaml --compose-file tests/integration/attachments/compose.readiness.test.yaml \
  --compose-file tests/integration/attachments/compose.fault.test.yaml --output /tmp/attachments-acceptance.jsonl
```

Выберите дополнительные сценарии через `--help`. Для rolling update передайте `--roll-hook` с обновлением одной реплики. Для повторного прогона используйте новое имя выходного файла. Код 1 означает ошибку проверки, код 2 означает, что сценарию не хватило инфраструктуры или хука.
