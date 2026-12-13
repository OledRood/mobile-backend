# Конфигурация наблюдаемости — реализовать

Добавьте `collector.yaml` с OTLP receivers, processors и exporters выбранной версии Collector. Укажите явные bind endpoints, внутренние сети, memory limits/batch и поведение при backpressure по уровню. Сопоставьте все три pipeline с реально развёрнутыми backend.

Добавьте конфигурации storage, Grafana provisioning/datasources, provisioning/dashboards и импортируемые dashboard JSON. На 4 — alert rules и runbooks. Пустой dashboard или debug exporter, который только печатает данные в stdout, не заменяют хранилища/доказательства из `contracts/observability.md`.

Не публикуйте OTLP/metrics/административные ports в общую сеть без необходимости. TLS и mTLS настроены по [матрице доверия](../../contracts/trust-matrix.md). экспорт Authorization и message bodies запрещён.
