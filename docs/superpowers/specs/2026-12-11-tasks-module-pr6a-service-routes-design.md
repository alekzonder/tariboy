# PR 6a: служебные маршруты, метрики, assessments и заголовки Usage

Дата: 2026-12-11. Статус: к исполнению после независимой builder-проверки.
Рамка этапа 2 и право автора принимать детальные решения без отдельного раунда
согласования зафиксированы в
[`2026-12-08-tasks-module-design.md`](2026-12-08-tasks-module-design.md).

## Зачем

После PR 5 осталось 19 SQL-пересечений между ядром и Tasks. Двенадцать из них
находятся в метрике и assessments и мешают перенести таблицы Tasks в отдельную
базу. Одновременно ядро вызывает Tasks напрямую для заголовков в `agent.usage`.
Нужен общий протокол core→module, а не ещё один предметный Go-интерфейс.

PR 6a переводит эти три потребителя на настоящий модульный сокет. Tasks
остаётся встроенным модулем в общей базе, поэтому каждый PR должен оставлять
`main` рабочим: вызов по сокету уже сейчас проходит ту же сериализацию,
активацию и обработку сбоев, что будет в отдельном процессе в PR 7.

Целевой boundary: **21 family imports / 16 core imports / 7 SQL crossings**.
Семь оставшихся записей принадлежат ночной очистке и уходят в PR 6b.

## Цели

1. Ввести `api.service_routes` для вызовов ядра к модулю. Не добавлять эти
   маршруты в operator gateway, operator OpenAPI или module-to-core OpenAPI.
2. Убрать 8 SQL-пересечений metrics и 4 assessment. Сохранить алгоритмы и все
   существующие формы ответов, числа, коды и тексты ошибок в обычной работе.
3. Перевести заголовки task/epic в `agent.usage` на тот же механизм, сохранив
   видимость от имени агента и fallback к исходному ключу.
4. Зафиксировать неизбежные окна согласованности и разные правила деградации
   для каждого потребителя.
5. Оставить общий механизм пригодным для других модулей: никаких имён Tasks,
   метрик или assessments в transport, активации, правах и клиенте.

## Не цели

- Вынос metrics и assessments в отдельный модуль. Это этап 3.
- `modules.call:<name>` и вызовы module→module. Это тоже этап 3.
- Ночная очистка, Compose, workflow images, `operations.write` и тонкая
  регистрация модуля. Это PR 6b/6c.
- Процесс и отдельная БД Tasks, handover и упаковка нового бинаря. Это PR 7.
- Перенос customer-discovery на service route: `resolveCustomerLogin` работает
  в `openStore` до запуска встроенного модуля. Временный seam остаётся до PR 7.
- Изменение алгоритмов метрики, форм assessments, видимости Tasks, CLI,
  prompt/Goal goldens, писем и ключей идемпотентности.
- Пагинация или фоновая доставка service-ответов. Текущий этап использует один
  bounded request/response на вызов; большие ответы не обрезаются.

## Анти-цели

- SQL или динамический идентификатор таблицы, передаваемый через service route.
- Вызов модуля при открытой транзакции или удерживаемом пишущем коннекте.
- Повторное использование `tasks.GetTask` для metrics/assessment: он
  нормализует регистр ключа, применяет visibility и загружает лишние данные.
- Молчаливая подмена внутренней ошибки модуля пустым ответом или `not_found`.
- Глобальные конфликты service route по имени: пространство имён принадлежит
  модулю, поэтому два разных модуля могут объявить одинаковое имя.
- Новый временный прямой вызов `internal/tasks` там, где уже введён протокол.

## Подходы

| Подход | Суть | Цена и следствие |
| --- | --- | --- |
| **A. Typed service routes и узкие snapshot-DTO** | Tasks отдаёт данные своих таблиц одним read-only snapshot; существующий core вычисляет метрики и записывает assessments | Больше явных DTO и три снимка у server report, но алгоритмы и числа остаются на месте; transport не зависит от предметной области |
| B. Вычисления метрики в Tasks | Модуль считает lead/status time, rework и workflow references; core добавляет AI и quality | Меньше полей DTO, но дублируются тонкие алгоритмы `leadTime`, `statusTime`, `taskWorkflows`, `workflowAt`; core всё равно сливает несколько источников |
| C. Schema-light JSON routes | Только имена маршрутов и raw JSON, без typed schemas | Меньше кода платформы, но слабее версионирование и проверка контракта; Usage всё равно требует правил частичной деградации |

Выбран **A**: он соответствует уже принятому в спецификации этапа решению
«настоящий протокол с первого шва» и не переносит численные алгоритмы между
пакетами. B отклонён из-за риска расхождений, C — из-за отсутствия проверяемой
схемы.

## Общий протокол `api.service_routes`

### Манифест и serving

`modproto.API` получает:

```go
type ServiceRoute struct {
    Name          string                       `json:"name"`
    Summary       string                       `json:"summary"`
    RequestSchema map[string]any               `json:"request_schema"`
    ResultSchema  map[string]any               `json:"result_schema"`
    Schemas       map[string]map[string]any    `json:"schemas,omitempty"`
}

type API struct {
    // существующие поля
    ServiceRoutes []ServiceRoute `json:"service_routes,omitempty"`
}
```

Имя состоит минимум из двух dot-separated lower-case слов и проверяется тем же
регулярным выражением, что `mail.kinds`. Summary обязателен. Request и result
schemas обязаны содержать `$ref`; компоненты собираются через
`internal/apischema.ResultSchemas`, с отказом при разных схемах под одним
именем. Дубликат имени внутри одного манифеста отклоняется. Поле входит в
`hasV2Sections` и `validateV2API`; нового permission нет, и объявлять service
routes может любой модуль.

`modkit.Module` получает `Services []modkit.Service`. Типизированный адаптер
`modkit.ServiceOf[Req,Resp]` одновременно:

- строит request/result schemas из named struct-типов;
- регистрирует `POST /services/<name>` с обычным envelope
  `{"ok":true,"result":...}` / `{"ok":false,"error":...}`;
- декодирует JSON, вызывает handler через существующий panic-safe путь и
  возвращает `modkit.Error` с сохранением status/code/message/details.

`FullManifest` формирует routes из фактически зарегистрированных services,
сортирует их и не даёт manifest отойти от кода. Пустой список остаётся omitted,
чтобы manifests других модулей не изменились.

### Активация и вызов ядра

`gateway.Gateway` хранит service routes как часть активного manifest и меняет их
в той же атомарной активации, что команды и routes. Проверяются только
дубликаты внутри кандидата; глобальных конфликтов между модулями нет.

Добавляется:

```go
func (g *Gateway) CallService(
    ctx context.Context, module, name string, in, out any,
) error
```

Поведение:

1. Найти `(module,name)` в активном manifest, снять регистрационный snapshot и
   освободить lock до сетевого вызова.
2. Отправить `POST /services/<name>` через существующий `gateway.Backend` с
   `Content-Type: application/json`, `X-Tariboy-Caller: core` и без Principal,
   Agent, Iteration, Authorization или Cookie. Предметный actor, если нужен,
   передаётся только в typed request.
3. Применить `ServiceTimeout`, по умолчанию **30 секунд на весь ответ, включая
   тело**. Автоматических повторов нет.
4. Request body ограничен **16 MiB**, success response — **64 MiB**; error body
   читается в пределах 64 KiB. Превышение success limit — protocol error, не
   пустой результат и не усечённый snapshot. Предел выше прежнего hook limit,
   потому что metrics snapshot содержит visits и events. Если реальные данные
   не помещаются, вызов честно завершается ошибкой; отдельная пагинация будет
   новым дизайном, а не скрытым уменьшением отчёта.
5. Typed non-2xx envelope превращается в `modproto.ServiceError` с исходными
   status/code/message/details. Невалидный success/error envelope или oversized
   response — обычная protocol error, которая на публичном API становится
   `500 internal`, а не деградацией.
6. Inactive/unknown module или route, down, dial failure и timeout возвращают
   `ServiceError{Status:503, Code:"module_unavailable", Msg:"module <name> is
   unavailable"}`. Транспорт не повторяет вызов сам.

`modproto.ServiceError` и `tasks.Error` реализуют один структурный метод:

```go
PublicError() (status int, code, message string, details map[string]any)
```

`api.ErrorResponse` использует этот интерфейс после существующей ветки
`api.UserError` и удаляет конкретный import `internal/tasks`. Остальные ветки
mail/assessment/metrics/registry/sentinels не меняются. Это даёт требуемое
сокращение core imports 17→16 без изменения ответов.

### Отдельный service-contract snapshot

Ни `internal/commands/testdata/openapi.json`, ни
`internal/moduleapi/testdata/openapi.json`, ни generated UI types не меняются.
Для Tasks добавляется только новый
`internal/modules/tasks/testdata/services.openapi.json`, генерируемый из тех же
manifest declarations. Команда обновления:

```bash
go test ./internal/modules/tasks -run TestServiceOpenAPISnapshot -update-service-openapi
```

Он описывает `POST /services/<name>` с request/result schemas и стандартным
error envelope. Снимок только растёт внутри PR; его генератор нельзя редактировать
вручную.

## Нейтральные контракты Tasks

Новый `internal/taskproto` содержит только DTO, малые provider interfaces и
adapter к generic `ServiceCallFunc`; SQL и бизнес-логики там нет. Пакет
добавляется в оба allowlist (`modkit/importguard` и Tasks boundary), поэтому
новых family imports не появляется.

```go
type ServiceCallFunc func(context.Context, string, string, any, any) error

type Services struct {
    Module string // пустое значение означает "tasks"
    Call   ServiceCallFunc
}
```

`Services` реализует три provider interfaces и при nil `Call` возвращает тот же
503 `module_unavailable`, что отсутствующий provider. `registry.Ctx` получает
`TaskServices taskproto.Services`, собранный над `Gateway.CallService`; старое
`Ctx.Tasks` остаётся до PR 6c для остальных потребителей.

## Три service routes

### `metrics.snapshot`

Request:

```go
type MetricsSnapshotRequest struct {
    Key      string   `json:"key,omitempty"`       // один task, exact key/current or old
    Since    string   `json:"since,omitempty"`     // report, stored time
    Until    string   `json:"until,omitempty"`     // report, stored time
    TaskKeys []string `json:"task_keys,omitempty"` // distinct non-empty AI keys of the period
}
```

Response содержит `tasks` и `workflows`, всегда arrays, не null. Для одного task
`tasks` пуст при отсутствии; это core превращает в прежний 404. Для report Tasks
выбирает:

- `status='done' AND completed_at >= since AND completed_at < until`;
- или задачи, чей current/old key входит в `TaskKeys`.

Каждый `MetricsTaskSnapshot` несёт:

- `id`, canonical `key`, `title`, `status`, `customer`, `workflow_digest`,
  `started_at`, `completed_at`;
- `aliases` — только старые ключи, canonical key остаётся отдельно;
- `visits`: `status`, `outcome`, `workflow_digest`, `entered_at`, `left_at`,
  `rejected_requests`, в прежнем порядке `task_id,sequence`;
- `changes`: спроецированные `status`, `created_at`, в прежнем порядке
  `sequence`, включая особые `task.created`/`task.imported` и отбор JSON;
- `customer_questions` — count открытых waits, где expected principal равен
  customer задачи;
- workflow versions с `name`, `version`, `digest`.

Tasks выполняет все эти чтения в **одной read-only транзакции**. Key и report
условия сохраняют прежнюю семантику: exact trimmed key, current key предпочтён
alias, никакого `NormalizeKey` или actor visibility. Получение всех данных
остаётся в `internal/tasks`; `taskproto` только сериализует его.

### `assessment.subject`

```go
type AssessmentSubjectRequest struct {
    TaskKey string `json:"task_key"`
    Agent   string `json:"agent,omitempty"` // subject iteration agent, без agent:
}

type AssessmentSubjectResponse struct {
    Found           bool   `json:"found"`
    TaskKey         string `json:"task_key"`         // canonical current key
    WorkflowDigest  string `json:"workflow_digest"`
    WorkflowVersion string `json:"workflow_version"`
    Linked          bool   `json:"linked"`
}
```

Tasks делает один read-only snapshot: current-key-first lookup с alias fallback,
workflow version и связь через assignee или actor в `task_events`. `Found:false`
и `Linked:false` — данные успешного ответа, из которых core формирует прежние
`400 invalid_assessment` с точными текстами. Visibility и `NormalizeKey` не
применяются. Evidence `task_event` по-прежнему не проверяется на существование.

### `task.titles`

```go
type TaskTitlesRequest struct {
    Agent string   `json:"agent"`
    Keys  []string `json:"keys"` // исходные AI keys, до 500 в одном вызове
}

type TaskTitlesResponse struct {
    Titles map[string]string `json:"titles"`
}
```

Tasks для каждого ключа вызывает существующий `GetTask` с
`tasks.AgentActor(request.Agent)`. В map попадают только непустые titles под
**исходным** ключом, не под canonical. Unknown, inaccessible, empty title и
ошибка отдельного `GetTask` опускаются. Core сортирует distinct keys, делит их
на batches по 500 и вызывает route после закрытия AI rows. Ошибка batch не
затирает titles успешных batches; ключи failed batch остаются bare, как ключи
failed individual lookup сегодня.

## Согласованность metrics

### `metrics.task`

1. Core вызывает `metrics.snapshot{Key}` и получает Tasks snapshot B.
2. Пустой список означает прежний `404 not_found`, `task %q not found`.
3. Core открывает одну read-only транзакцию C: fallback image versions, lifetime
   AI по current+old keys и latest assessment quality. Существующие
   `taskMetrics`, sorting, rounding и null semantics работают без изменений.

Tasks metadata относится к B, AI/quality — к C. Запись или удаление между ними
не смешивается внутри одного SQL statement, но отчёт явно является сочетанием
двух снимков. Отсутствие/падение Tasks — `503 module_unavailable`; нельзя
выдавать ложный 404. Typed internal error и protocol error пробрасываются.

### `metrics.server`

Для ограничения payload по существующим AI keys используются три снимка:

1. **Core A, read-only:** fallback image versions и period AI rows. Транзакция
   закрывается. Из rows берутся distinct non-empty task keys.
2. **Tasks B, read-only:** `metrics.snapshot{since,until,task_keys}`. Tasks
   выбирает done-in-period и задачи периодных AI keys и отдаёт всё необходимое.
3. **Core C, read-only:** lifetime AI и latest quality по current+old keys из B.
   Fallback map повторно используется **из A**, поэтому image-version fallback
   периода и lifetime не происходит из разных core snapshots.

После этого существующий `data.report` вычисляет ответ без изменений.

Следствия, принимаемые явно:

- period usage зафиксирован в A, task selection — в B, lifetime/quality — в C;
- задача, завершившаяся между A и B, может попасть в done aggregates, хотя её
  period AI отсутствует в A;
- lifetime может включать AI/assessment, появившиеся после A;
- metadata конкретной задачи и её visits/events согласованы внутри B;
- `usage_without_task` по-прежнему вычисляется только по исходному
  `ai_requests.task_id IS NULL/''` из A и никогда не пополняется за счёт
  tagged-but-unresolved задач.

Если B недоступен (`503 module_unavailable`, включая отсутствующий module/route,
down, dial и timeout), report отвечает core-only: rows из A, пустой Tasks data,
нулевые task aggregates, unresolved tagged iterations под workflow `none`.
Typed non-503 error, invalid response и oversized response не деградируют в
пустые данные. Core C не вызывается после failed B.

## Assessment validation window

`assessment.Add` сохраняет текущий порядок отказов:

1. no assessor iteration и static validation;
2. core read-only транзакция A для assessor/subject iterations (missing assessor
   допускается, missing subject даёт прежний invalid_assessment), затем close;
3. при непустом task key — `assessment.subject` со snapshot B;
4. core write transaction C только для record + ровно трёх axes + violations,
   включая существующий public id и сортировку axes.

Никакого вызова модуля внутри A или C нет. До C любые ошибки оставляют все три
таблицы без изменений; внутри C прежняя полная откатность сохраняется.
Iteration-only add вообще не вызывает Tasks и работает без него.

Task validation/snapshot больше не атомарен с insert. Между B и C задача может
изменить assignee/workflow или быть удалена; сохранённый assessment отражает B,
как immutable historical snapshot. Это то же допустимое состояние, что изменение
сразу после прежнего commit, только окно начинается раньше. Наличие FK не
добавляется: assessments намеренно переживают задачи и агентов.

Task-bearing add при unavailable Tasks получает `503 module_unavailable` и
ничего не пишет. Unknown/unlinked сохраняют точные `400 invalid_assessment`.
Non-503 и protocol errors не подменяются unknown task. Timeout до C не создаёт
дубликат, потому что insert ещё не начался, и transport его не повторяет.

## Деградация по маршрутам — единая таблица

| Потребитель | Нет/недоступен Tasks | Unknown/individual failure | Другие ошибки |
| --- | --- | --- | --- |
| `metrics.task` | `503 module_unavailable` | Прежний 404 по пустому found | Пробросить, не подменять 404 |
| `metrics.server` | Core-only report, task aggregates = 0 | Отсутствующие задачи просто не входят в snapshot | Пробросить, не делать core-only |
| `assessment.add` без task key | Работает без вызова | Прежние iteration errors | Как прежде |
| `assessment.add` с task key | `503 module_unavailable`, ноль строк | Точный `400 invalid_assessment` | Пробросить, ноль строк до insert |
| `agent.usage` | HTTP 200, bare original keys | Bare original key; untagged остаётся `untagged` | То же: текущий код игнорирует все title errors |

## Что остаётся исполнителю

- Имена неэкспортированных helpers и разбиение больших реализаций на файлы.
- Организация test fakes: локальный Tasks provider для parity, scripted remote
  для transport/degradation и минимум один тест через настоящий module socket.
- Точный порядок докоммитных проверок внутри задач, не меняющий смысл плана.
- Новые benchmark-замеры service path; существующие числовые эталоны нельзя
  подгонять под изменение производительности.

Не остаётся на выбор: key semantics, snapshot order, ошибки и деградация,
response limits, actor visibility Usage, batch size, assessment window,
неизменность operator/UI contracts и boundary targets.
