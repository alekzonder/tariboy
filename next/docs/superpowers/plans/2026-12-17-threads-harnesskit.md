# Threads и HarnessKit — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Выпустить Linux next с аудитом AI proxy, независимыми пользовательскими диалогами и программным исполнением итераций.

**Architecture:** Один shim управляет одним активным исполнением. Ядро хранит метаданные, harnesskit даёт нативную историю и поток событий. Опциональный proxy остаётся в daemon.

**Tech Stack:** Go 1.26.3+, SQLite, Unix sockets, JSON-RPC, WebSocket, ACP v1, Codex App Server, tmux.

**Spec:** [Согласованный дизайн](../specs/2026-12-17-threads-harnesskit-design.md). Пути ниже относительно next.

## Global Constraints

- По одному PR на этап, начиная с этого документа. Для каждой реализации сначала зафиксировать провал указанного теста, затем добиться PASS той же командой, проверить затронутые пакеты, обновить документацию и сделать коммит только по своим путям.
- Изоляция HOME, TARIBOY_BASE_DIR и TARIBOY_RUNTIME_DIR, приватные сокеты, управляемый upstream. Не использовать пользовательские сессии, живые данные, ключи или порт 9990 для тестов.
- Сохранить независимые Go-модули и проверку границ. Нет импортов старого дерева, миграций, UI, внешних модулей для базовой работы, очередей сообщений или автоматической смены транспорта.
- После RPC правок выполнить `go generate ./internal/cli/remote`. До PR проверить diff, `make check` в next и корневой `make module-names-check`. Для этого внутреннего Markdown проверить только diff. Дождаться всех трёх зелёных проверок PR, выполнить rebase merge в main. Каждый следующий PR строить на актуальном main.
- При изменении зависимостей закреплять публичные Go-версии по коммиту из main. Для выпуска использовать scripts/set-version.sh, full-check и проверку внешнего потребителя.

## Review Focus

1. Поздний ответ от старого процесса не должен отзывать новый доступ или закрывать новый запрос.
2. Потеря связи при первом persistent-запросе не должна приводить к повтору работы.
3. Одновременные send и завершение генерации не превращают уже выбранное уточнение в следующий ход.
4. После разрыва потока или переполнения буфера наблюдатель видит пропуск, чтение не блокирует генерацию.
5. Приватные данные остаются вне обычных событий, логов и выдачи сторонним модулям даже при ошибке.

## PR 1. Аудит proxy и единицы учёта

### 1.1. Хранилище и просмотр обращений

- [ ] В `libs/aiproxy/transcript_test.go` написать TestTranscriptLifecycle. Проверить `len(calls)==3` после поздней записи и двух reindex, идентичность тела, gzip и расходы без повторного начисления. Проверить отсутствие секретов при выключенных телах, запрет ссылок, обрыв HTTP и повторную выдачу доступа. RED через `go test -C libs/aiproxy ./...`.
- [ ] В `libs/aiproxy/proxy.go`, `forward.go`, новых `transcript.go`, `timeline.go` реализовать `Owner{Agent, Iteration, Thread string}`, `PrepareOwner(ctx context.Context, o Owner, run string) (map[string]string,error)`, `FinishOwner(o Owner, run string)`, `UsageOwner(ctx context.Context,o Owner) (Usage,error)`. Сохранить текущие вызовы агента. Хранить временную привязку запуска отдельно от стабильного счёта. Сверять активные threads при открытии. Разбирать JSON и SSE OpenAI и Anthropic, различать отказ, разрыв, частичное тело. Ограничить память. Сохранять метаданные и по флагу тела в закрытом каталоге владельца. Сериализовать запись и компрессию.
- [ ] Добавить `Transcript(ctx context.Context,o Owner,after int64,raw bool) (Page,error)` и `Reindex(ctx context.Context) error` для нормализованного просмотра и явного raw. Восстанавливать индекс по ID, не изменяя суммарный счётчик. Проверить повторное открытие, неполные записи и смену инструкций. GREEN и `GOWORK=off go test -C libs/aiproxy ./...`. Коммит библиотеки.

### 1.2. Интерфейс оператора

- [ ] Проверить в `internal/api/transcript_test.go` TestTranscriptAccess через `go test ./internal/api` до и после реализации. Проверить отсутствие доступа к телам у модуля, отказ при неверном владельце и диагностируемое переполнение RPC.
- [ ] Изменить `internal/config/config.go`, `internal/daemon/daemon.go`, `internal/api/{api,commands,transcript}.go`, CLI и `docs/docs/architecture/ai-proxy.mdx`. Включать тела только настройкой proxy, добавить `tariboy transcript` с указанием владельца и `tariboy daemon reindex`. Сохранить daemon usage. Проверить CLI и сгенерированный каталог. Коммит интеграции.

## PR 2. Независимая библиотека harnesskit

- [ ] Добавить модуль `libs/harnesskit` в go.work, scripts/core-boundaries.py и проверку сборки. В `session_test.go` проверить TestSessionContract с имитаторами трёх harness через `go test -C libs/harnesskit ./...`. Задержать финальный ответ, проверить немедленный возврат Send, идентичность ID, гонку steering, отмену, отказ в разрешении, отсутствие второго хода.
- [ ] В `catalog.go`, `session.go`, `wire.go` описать `Inspect(ctx context.Context,name string) (Capabilities,error)`, `Open(ctx context.Context,c Config) (*Session,error)`, методы `Send(text string) error`, `Cancel() error`, `Respond(id,choice string) error`, `History(ctx context.Context) ([]Event,error)`, `Close() error` и упорядоченные события. Схемы общих полей и harness_options, проверка конфликтов и реальной поддержки. Отделить неизвестные возможности от отсутствующих.
- [ ] В `acp.go` и `codex.go` реализовать handshake, start/load/resume, передачу stdin/stdout, настройку среды, native history, таймауты, границы сообщений, разрешения, steering и завершение детей. Не делать скрытого fallback. Проверить model, effort, permission_mode и маршруты proxy для каждого адаптера. Запустить `GOWORK=off go test -C libs/harnesskit -race ./...`, записать результаты изолированных проб реальных бинарников и версии. Коммит модуля и README.

## PR 3. Управление процессами и сервис Threads

### 3.1. Shim

- [ ] В `core/shim/session_test.go` проверить TestSessionReconnect через `go test -C core ./shim`. Разорвать подключение между частями ответа, получить тот же запуск и открытое подтверждение, вызвать переполнение, проверить явный gap, отсутствие зависания и отклонение устаревшего решения.
- [ ] В `core/shim/session.go`, `core/internal/execution/session.go` и `cmd/tariboy-shim` добавить режим session с приватным каналом, проверкой владельца и запуска. Реализовать `LaunchSession(ctx context.Context,s SessionSpec) error`, команды status/send/history/cancel/respond/unload, курсор событий и конечный результат. Защитить секреты, отделить кадры от stdout-логов, сохранить exec и tmux. Закрепить зависимость в go.mod и scripts/core-consumer-test.sh. GREEN, коммит.

### 3.2. Threads в ядре

- [ ] В `core/threads_test.go` проверить TestThreadLifecycle через `go test -C core ./...`. Проверить ленивый старт, параллельный send, busy, выгрузку, повторное подключение без второго процесса, невосстановимый контекст, историю и фильтр cwd.
- [ ] В `core/{core,threads,options}.go` и `core/internal/thread/store.go` добавить `Runtime.Threads`, `Create(ctx context.Context,in ThreadConfig) (Thread,error)`, Get/List/Update/Remove, `Send(ctx context.Context,id,text string) error`, History, Watch, Respond, Cancel и Unload. Применить модель транзакций core.db только к метаданным. Таймаут 15 минут настраиваемый. Запрет выгрузки при активной работе, открытом разрешении или невозможности восстановления. Подключить хуки proxy, журнал ядра и восстановление идентичности при старте. Проверить изолированное встраивание без daemon. Коммит сервиса и документации.

## PR 4. Операторские команды, поток и REPL

- [ ] В `internal/api/threads_test.go`, `internal/cli/thread_test.go` проверить TestThreadCommands и TestThreadAttach через `go test ./internal/api ./internal/cli/...`. Отдельно проверить отмену, подключение двух клиентов, отзыв доступа при доставке и поздние ошибки.
- [ ] В `internal/api/threads.go`, `internal/daemon/transport`, `internal/cli/thread.go` связать сервис с RPC, последовательными WebSocket-уведомлениями, CLI и независимыми разрешениями модулей для метаданных, чтения и управления. Только оператор принимает решения и видит тела transcript. Ограничивать кадры и отключать медленных читателей без остановки процесса.
- [ ] Проверить все команды из раздела Threads дизайна, harness list/inspect, ответы на запросы разрешений, help и JSON. Watch только наблюдает. Attach читает ввод параллельно с ответами, выход оставляет генерацию. Проверить `scripts/threads-test.py` на временном сервере, включить в Makefile, обновить справку и документацию, коммит.

## PR 5. Автономные агенты и нативная история

- [ ] В `core/iteration_session_test.go` проверить TestPersistentIteration через `go test -C core ./...`. Проверить две итерации с уникальными временными правами, подтверждение первого промпта, неизвестный результат, явный отказ, потерю контекста, сброс и временный сбой.
- [ ] Изменить `core/{agent,iteration,prepare,loop}.go`, внутренние хранилища agent и iteration, CLI и `internal/api/core.go`. Реализовать execution_mode exec по умолчанию, tmux, session и политики fresh по умолчанию и persistent. Сохранять предварительную привязку до подтверждения. Выдавать полный промпт только при создании, затем динамические данные и новые письма. Сохранять рабочее окружение, локальные навыки и инструменты. Не менять agent start.
- [ ] Добавить `Agents.ResetSession(ctx context.Context,name string) error`, `Iterations.Send(ctx context.Context,id,text string) error`, историю и диагностику. Проверить agent session reset, iteration send, историю с явным охватом и core.log, изоляцию от threads, exec/tmux, дедлайны и перезапуск. Обновить документы и интеграционные тесты, коммит.

## PR 6. Проверка дистрибутива и релиз

- [ ] Сверить дизайн с реализацией и закрыть расхождения с регрессиями до выпуска. Проверить отдельные версии Go-модулей и `bash scripts/core-consumer-test.sh --published-deps`. Проверить штатные сценарии установки, обновления, shim и восстановления на временных данных.
- [ ] Для текущей линии выполнить `bash scripts/set-version.sh 0.902.0`, `bash scripts/set-version.sh --check`, `make full-check`. Коммит версии и отчёта. После CI и rebase merge сверить дерево и отправить тег next-v0.902.0. Дождаться обоих Linux-архивов, install.sh, release.json, SHA256SUMS и проверить неизменность stable Latest.
- [ ] Проверить активные операции, установить опубликованный тег штатным update, проверить статус процесса, версию, ссылки и RPC. Повторить сценарии CLI, REPL, всех поддерживаемых адаптеров, истории, proxy и восстановления на установленных бинарниках с изолированным состоянием. Зафиксировать результаты и ограничения.
