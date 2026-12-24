# Tariboy Web UI · Threads и подключаемые интерфейсы — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Открыть в браузере тред на одном из двух серверов, отправить сообщение, увидеть поток и ответить на запрос разрешения. Подключить внешний UI-модуль без пересборки приложения.

**Architecture:** Один UI Host поставляет код. Серверы Workspace предоставляют данные через сгенерированные клиенты. Threads и динамические модули работают через публичный UI SDK. Приватный runtime управляет соединениями, кешем и жизненным циклом.

**Tech Stack:** Go 1.26.3+, Node.js 24, npm Workspaces, Make, Next.js с экспортом статики, React, TypeScript, Vite, TanStack Query, Zustand, Storybook, Vitest, Testing Library, Playwright и axe-core.

**Spec:** [29 решений по Web UI](../specs/2026-12-24-next-web-ui-design.md) · [Контракты API и SDK](../specs/2026-12-24-next-api-clients-design.md)

## Global Constraints

- Начальная ветка `feat/next-web-ui`, снимок `6f5fce4f`. Рабочий каталог и все пути — `next/`, кроме явно названных workflow в `../.github/workflows/`. Прочитать `AGENTS.md`, `README.md`, `docs/docs/development.mdx`, профильные страницы и обе спецификации. Новая реализация не импортирует старую.
- Пользователь выбрал вариант C и работу через субагентов. Каждая задача ниже — граница отдельного PR с собственным worktree, исполнителем, тестом и ревью. Технические имена новых файлов, интерфейсов и PR здесь являются решениями плана.
- Первый продукт — Threads в режиме Session. Полный интерфейс агентов, Images, Tasks, Tauri, Plan Mode, серверная синхронизация настроек, перенос данных и новые проекты миграций вне объёма. Проверка расширяемости выполняется на Echo.
- Весь текст UI на английском. Использовать текущие компоненты, токены и знак Tariboy. Проверять от 320 px, управление клавиатурой, фокус, контраст, ошибки и WCAG 2.2 AA. Только одна реализация экранов. Исходный mockup остаётся отдельно.
- Один источник исполняемого UI, без дополнительного запроса доверия. Trusted JS разделяет полномочия приложения. Никогда не загружать код с серверов данных при переключении Workspace. Никаких глобальных симлинков, SSE, ручных копий типов RPC, установки Node.js для работы демона или модуля UI.
- `local` только на loopback. `secure` с HTTPS, mTLS и собственными учётными данными пользователя. Допускать точные Origin. Не сохранять токены или WS-билеты в URL, логах или настройках.
- Каждый запуск тестового демона получает временные `HOME`, `TARIBOY_BASE_DIR`, `TARIBOY_RUNTIME_DIR`, свой временный порт и очистку только собственных процессов. Не использовать живой порт 9990. Для каждого worktree отдельные порты preview. Не останавливать пользовательские службы.
- Команды записи не ставятся в очередь и не повторяются автоматически. Отказ одной цели не срывает работу остальных. Ограничения текущего клиента — 16 подписок, 32 одновременных RPC, 1 МиБ на кадр. Проверять штатную деградацию.

## Review Focus

- Одинаковые ID тредов и одинаковые имена разных серверов не смешивают черновики или команды. Проверки W2 и T3b.
- Первый снимок приходит перед ACK подписки, компонент успевает закрыться. W2 не теряет данные и освобождает подписку.
- Генерация принята, ответ RPC потерян, событие приходит после смены треда. S4 и T3b исключают повтор команды и дублирование сообщения.
- Из двух одновременных запросов один подтверждён в TUI. Статус остаётся `permission`, второй запрос доступен. S5b и T4.
- Вкладка меняет Workspace во время загрузки виджета, модуль отключён, другой сервер предлагает одноимённый скрипт. H4b не активирует устаревший код.

---

## Phase 0. Как вести работу

**B0 — исходная ветка.** [Спецификация](../specs/2026-12-24-next-web-ui-design.md),
макет, дизайн-система и каталог Storybook уже отправлены в `feat/next-web-ui`.
При начале реализации оформить их как базовый PR с этим планом. До вливания
в main от него можно вести независимые локальные worktree. После вливания
перенести на свежий main только собственные коммиты дочерних веток.
Не переносить повторно коммиты макета. Сначала проверить фактический состав
веток через `git range-diff`.

### Выполнение каждой задачи

1. Координатор проверяет готовность входов. Даёт свежему субагенту ровно одну задачу, базовый SHA, границы файлов, входы, выходы, список проверок и отдельный git worktree. Другие изменения не откатывать. Фикстуры, stories, экспорты и документация меняются вместе с владельцем функции.
2. Исполнитель показывает красный тест нужного поведения, минимальную реализацию, зелёный тест и проверку соседнего сценария. Ошибка установки или компиляции чужой ветки не служит доказательством RED. Для RPC выполнить `go generate ./internal/cli/remote`, `make generate-clients`, `make clients-check`. Для Go учитывать `GOWORK=off`, порядок публикации версий библиотек для потребителей и автономные проверки. Сгенерированные конфликты разрешать регенерацией.
3. Перед коммитом проверить полный diff и `git diff --check`, затем staged diff и `git diff --cached --check`. Включать только файлы задачи. Исполнитель возвращает SHA, результаты, ссылки на сценарии, скриншоты для UI и известные ограничения.
4. Независимые субагенты проверяют соответствие спецификации и затем качество кода. Исполнитель исправляет замечания, проверяющий повторяет проверку. На одной ветке одновременно пишет один исполнитель. При ограничении числа субагентов освободить слот под ревью вместо запуска ещё одной ветки.
5. Интегратор обновляет ветку через rebase на свежий `origin/main`, повторяет затронутые тесты, оформляет отдельный PR и дожидается обязательных проверок. В main — только rebase merge по согласованному порядку. После вливания сверить итоговый SHA. Не блокировать независимые ветки из-за отклонённого PR.
6. Локально на интеграционных границах выполнить `make check`. Для изменений поставки выполнить `make full-check`. Не дублировать все проверки при каждом небольшом изменении. Перед выпуском провести отдельное ревью объединённой ветки. Выпуск, тег и развёртывание выполняются после объединения проверенных PR по процедуре ниже.

### Граф PR и контрольные результаты

**Самый короткий путь до первого разговора** — B0 → F1 → (W1 и S1 параллельно) → W2 → T1 → T2.
Для T2 нужны работающий tariboyd и настоящий браузер. Автоматический тест
использует управляемый процесс harness. Он не подтверждает работу с живым
провайдером модели. Для пользовательской проверки доступен тот же экран
через `make ui-dev`. При наличии отдельно настроенного тестового провайдера
и согласованных расходов проверить короткий запрос в изолированной сессии.
Иначе отметить проверку с реальной моделью как пропущенную.
H3 нужен для отдельного устанавливаемого UI Host.

| PR | Обязательные входы | Что можно проверить после вливания |
| --- | --- | --- |
| F1 | B0 | Общий npm и Storybook без потери макета |
| H1 | B0 | Установка и обнаружение проверенных assets |
| S5a | B0 | Единые режимы, отсутствие неявного повышения прав |
| W1 | F1 | Оболочка и экран Threads через публичный контракт |
| S1 | F1 | Разделённые клиенты, потребитель вне репозитория |
| H2 | H1 | Исправление конфигурации остановленного модуля |
| H3 | H2, W1 | Статика и прямой URL на отдельном порту |
| W2 | W1, S1 | Два сервера, разделение профилей и единый кеш |
| S1b | S1 | Привязка постоянных данных к установке и владельцу |
| S4 | S1 | Однозначное сопоставление Send и события |
| S5b | S5a | Актуальные ожидающие разрешения и варианты ответа |
| W3 | W2 | Воспроизводимая ссылка на Playground |
| W4 | W3 | Команды, Inspector и источники Attention Center |
| T1 | W2 | Реальный список и создание на выбранной цели |
| T2 | T1 | Первая отправка, поток, отмена и повторное открытие |
| T3a | T2, W3 | Разрывы, длинная история, переключение без утечек |
| T3b | T3a, S1b, S4 | Черновики после обновления страницы и потерянный ответ |
| T4 | T3b, W4, S5b | Разрешения, действия и внимание на реальных Threads |
| S2 | S1, H1 | Динамический Watch, совместимость и недоступность API |
| S3 | S2, W2 | Типизированные потоки и сохранение thread.watchEvents |
| H4a | W1, S1 | Прототип динамического UI с одним React |
| H4b | H3, H4a, W2, S2 | Независимый Echo на двух серверах |
| R1 | T4, H4b, S3 | Проверенная интеграция, разграниченные проверки CI |
| R2 | R1 | Проверяемые релизные артефакты без публикации |
| S5c | R2, S5b | Отдельное продолжение для Session-итераций агента |

**Параллельность.** После базового PR начать F1, H1 и тесты адаптеров S5a.
Освободившихся исполнителей направлять в W1 и S1, затем W2 и T1.
Отдельный субагент визуального контроля проверяет доступный сценарий, пока
другой работает над следующим независимым PR. Максимум активных исполнителей
зависит от доступных слотов. Независимость в таблице не снимает правил ниже.

- Владельцы меняют файлы только в своих worktree. Очередь правок схем и
  снимков ведёт один интегратор. Предпочтительный порядок при одновременной
  готовности — H1, S1, S1b, S4, S5a, S5b, S2, S3. Не ждать неготовый
  независимый PR. После каждого вливания пересобрать снимки у следующей ветки
  на свежем main. Единственный источник контрактов — объявления Go.
- Аналогично сериализовать изменения корневого lock-файла, Makefile, go.work
  и публичных экспортов. Сначала согласовать зависимости пакетов, затем
  обновлять lock через npm. При изменении Go-библиотеки проверить версию
  в потребителях с отключённым go.work, не полагаться на локальный replace.
- Главный интерфейс W1 → H3 — статический `ui/out/`. H3 → W2 —
  `GET /ui/config` с необязательным `default_server: {name,url,mode}`.
  Для раннего W2 достаточно подставной конфигурации. W1 → H4 —
  `runtime.register(module): Dispose`. W2 → T — типизированный дескриптор
  над клиентом S1. W4 → T4 — реестры команд, поиска и внимания.
- Два обязательных показа до финальной интеграции — T2 в Web App и T4
  в Playground и Web App. Передать прямые ссылки, настройки изолированной
  цели и только проверенные сценарии. Замечания по дизайну воспроизводить
  в Storybook, по взаимодействию — в Playground, по протоколу — на API.
  Предлагать пользователю один конкретный сценарий за раз.

### Покрытие решений спецификации

| Разделы | Владелец результата |
| --- | --- |
| 1–3, 14–15 | H1–H4b, W2, R2 |
| 4–7 | S1–S4, H1, W2 |
| 8–12 | S1b, S4, W2, T1–T3b |
| 13, 16–19 | W1, W4, T4 |
| 20–22 | S5a, S5b, T4. Ожидание агента — S5c после первой поставки |
| 23–25 | F1, S1, W1, H4a, R1 |
| 26–29 | F1, W3, T1–T4, R1 |

Далее задачи сгруппированы по владельцам файлов. Для запуска используется
граф выше. После успешных проверок каждого PR оформить коммит и провести
ревью по общему порядку.

## Основание и идентичность

### Task F1. Единая установка пакетов и самостоятельная дизайн-система

**После B0.** Владелец сборки отвечает за `package.json`, `package-lock.json`,
`tsconfig.base.json`, `.gitignore`, `Makefile` и `ui/README.md`.
Перенести `ui/design-system/` в `libs/design-system/`, обновить `ui/{mockup,stories,.storybook}/`,
`ui/tsconfig.json`, `ui/package.json` и `sdk/typescript/package.json`.
Выход — `@tariboy/design-system` с теми же экспортами, включая `Composer`,
`Message`, `WorkspaceShell`, и отдельными `./styles.css`, `./tokens.css`.

- [ ] RED. В `scripts/ui-boundaries.test.mjs` проверить `assert.equal(violations([featureFile, moduleFile]).length, 2)` на временных файлах с настоящими импортами. В проверке Storybook сохранить `assert.deepEqual(missingComponents, [])` после переноса. Запустить `node --test scripts/ui-boundaries.test.mjs` и подтвердить отказ до реализации.
- [ ] Создать приватный корневой npm workspace внутри `next/`. Включить `ui`, TS-пакеты из п. 25 спецификации и пока единый `sdk/typescript`. React и React DOM — peer dependencies библиотек. Объединить lock-файлы, согласовать одну версию Playwright и `@playwright/test`, добавить Vitest, Testing Library, jsdom, ESLint. Сохранить NodeNext для SDK и bundler для UI. Перенести знак в общий локальный ресурс, убрать зависимость основной сборки от `mockup/public`.
- [ ] Реализовать `violations(files: string[]): string[]` в `scripts/ui-boundaries.mjs` через разрешение импортов TS, включая относительные, псевдонимы, реэкспорты и динамические литералы. Правила из п. 24. Сохранить автономность от корневого дерева. В `ui/.storybook/check.mjs` находить экспорты в библиотеке. Проверять весь каталог и каждый новый компонент.
- [ ] В `Makefile` выбирать Go-каталоги через `$(dir $(wildcard libs/*/go.mod))`. Проверить перечисление модулей в `scripts/core-boundaries.py`. Убрать зависимость от вложенного `sdk/typescript/node_modules/.bin/playwright`. Одна установка `npm ci` на задачу CI, независимые `clients-check` и `ui-check` без одновременного удаления зависимостей. Сохранить `make build-core` без npm. Добавить `ui-check` (границы, типы, формат, lint и тесты), `ui-mockup`, `ui-storybook`, `ui-test`, `ui-visual-check`. Последний поднимает статический Storybook на временном порту, запускает проверку с `STORYBOOK_URL` и завершает свой процесс.
- [ ] GREEN. `npm ci && node --test scripts/ui-boundaries.test.mjs && make clients-check ui-check ui-visual-check`. Проверить `npm run build:mockup -w ui` и `make -n test`. Исходная база — 50 компонентов и 178 stories. Проверить отсутствие потерь по именам, не фиксировать потолок числа stories. В отдельном каталоге проверить `npm pack` и импорт публичных экспортов.
- [ ] Коммит `Share the design system and workspace tooling across next packages`.

### Task S1b. Подтверждённая идентичность сервера для постоянных черновиков

**После S1.** Внутреннее решение плана для открытого вопроса п. 11. В W2 до
проверки идентичности достаточно локального ID записи и памяти. Публичный
вызов `daemon.identity({}) → {installation_id: string, principal_id: string}`
не зависит от меняющегося `daemon.status.instance`. Имена в URL остаются
читаемыми, идентификаторы никогда не служат удостоверением доступа.

- [ ] RED. В `internal/daemon/identity_test.go` и `internal/daemon/transport/identity_test.go` добавить `TestIdentityScope`. Проверить `first == afterRestart`, `first != otherBase`, `alice != bob`, неизменность владельца после смены сессии, отказ без допуска. `go test ./internal/daemon/... -run TestIdentityScope` должен выявить отсутствие метода.
- [ ] В `internal/daemon/identity.go` создать один приватный файл идентификатора на BaseDir при удержании блокировки. В `internal/daemon/{daemon,server}.go` и `internal/daemon/transport/{auth,server}.go` передать ID установки и аутентифицированного владельца в контекст запроса. Для local — локальный профиль. Не возвращать ID токена, его значение, имя файла или корневые полномочия. Для secure идентичность должна совпасть на HTTP и WS. В `internal/api/api.go` зарегистрировать ответ только на обычных разрешённых входах. Не включать admin/recovery.
- [ ] GREEN. Повторить тесты, регенерировать API и клиенты по общему правилу. В `sdk/typescript/daemon.test.ts` сравнить результаты двух серверов, проверить отказ при отзыве сессии. `bash scripts/browser-client-test.sh` проходит. Изменение адреса или установки не раскрывает прежние черновики.
- [ ] Коммит `Scope client persistence to the authenticated installation and owner`.

## Workbench и инфраструктура React

### Task W1. Первый экран Threads через публичный SDK

**Зависит от F1.** Вход — компоненты и токены дизайн-системы. Создать `libs/ui-sdk/{package.json,src/index.ts,src/module.ts,src/navigation.tsx}`, `ui/app/{layout,page}.tsx`, `ui/next.config.mjs`, `ui/runtime/{registry,navigation}.ts`, `ui/runtime/provider.tsx`, `ui/workbench/shell.tsx`, `ui/features/threads/index.tsx`. Обновить `ui/{package.json,tsconfig.json}`, lock и `Makefile`.

**Контракт.** `Dispose = () => void`, `UiModule = {id:string; activate(ctx:ModuleContext):Dispose|void}`, `defineModule(m:UiModule):UiModule`, `runtime.register(m:UiModule):Dispose`. Контекст даёт `screens.register({id,path,scope,component})` и `slots.register(slot,{id,component,order?,when?})`, оба возвращают Dispose. `useWorkspaceContext()` выдаёт screen, resource и selection с типом `ResourceRef={serverId:string;type:string;id:string}`. `Link` и `useNavigation().open(screen,{serverId?,params?,target?})` используют один генератор адресов.

- [ ] В `ui/runtime/registry.test.tsx` проверить `ordersAndDisposes` двумя модулями с одинаковым локальным ID, равным порядком и обратной регистрацией. `expect(ids()).toEqual(['a.row','b.row'])`, после снятия A — `expect(ids()).toEqual(['b.row'])`. Добавить отсутствие слота, повторную активацию, откат при исключении и сбой одного виджета.
- [ ] RED — `npx --no-install vitest run ui/runtime/registry.test.tsx` падает без registry.
- [ ] Реализовать области имён, вклад в чужие слоты, границу ошибок и очистку владельца. Подключить встроенный модуль `core` со страницей Threads и пустым состоянием через общий реестр. Расширить WorkspaceShell третьей панелью. Пустой Inspector скрыт.
- [ ] В Makefile добавить `ui-build` для статического экспорта и `ui-dev` для локального приложения с обновлением при изменениях. Реализовать маршруты §16 через History API после гидратации, `popstate`, реальные href и `target: "new"`. В dev перенаправлять только клиентские пути `/w/*` на точку входа. Next.js в production выдаёт статический экспорт для H3. В тесте `historyRoundTrip` проверить Back, Forward, прямой вход, отсутствующий модуль и неизвестный сервер без сетевого подключения.
- [ ] GREEN — повторить Vitest, выполнить `make ui-build && test -f ui/out/index.html`. Коммит `Render Threads through the public workbench registry`.

### Task W2. Рабочие пространства, подключение и общие Watch

**Зависит от W1 и S1.** Создать `ui/runtime/{connections,workspaces,preferences,queries}.ts`, `ui/workbench/servers.tsx`, `libs/ui-sdk/src/data.ts`. Обновить provider, публичные экспорты, зависимости TanStack Query и Zustand, `Makefile` и `ui/README.md`.

**Контракт.** Для T1 использовать типизированные операции вида `{method:'core.thread.list', version, bind:(c:RpcClient)=>createCoreClient(c).core.thread.list}`. `useWatch(op,params,{serverId})`, `useQuery(op,params,{serverId})` дают data, isLoading и error. `useWorkspaceWatch(op,params)` возвращает `{data:[{serverId,value}],errors,isLoading,isPartial}`. `useMutation(op,{serverId,strategy})` даёт mutate, isPending и error по §12. `useRpcClient(serverId):RpcClient` возвращает фасад из S1 без login/close. `useConnection(serverId)` даёт статус. `useServers({api,version})` и `useApiAvailable` учитывают совместимость.

- [ ] В `ui/runtime/workspaces.test.tsx` добавить `isolatesProfiles`, `partialWorkspace`, `sharesEarlyWatch`. Два наблюдателя, снимок до ACK, `expect([watch.calls,read.calls]).toEqual([1,0])` для счётчиков тестового транспорта. Отписка после последнего, включая уход до ACK. Проверить `9007199254740993n`, одинаковые ID на A и B, сбой B, выход, поздний ответ A и повторный вход другим пользователем.
- [ ] RED — `npx --no-install vitest run ui/runtime/workspaces.test.tsx` падает без провайдера данных.
- [ ] Реализовать создание Default один раз, управление группами и серверами через Zustand. При наличии `GET /ui/config` взять `default_server?:{name,url,mode}` от H3, в dev допустить пустую конфигурацию. Локальный serverId сохраняется при переименовании. Удаление Workspace исключает только членство. `usePreference(key,initial,{scope,serverId?})` изолирует device, workspace и server по §11. Ключи каждого модуля имеют отдельное пространство имён. До S1b привязанные к владельцу данные, в том числе черновики и пути, только в памяти.
- [ ] Владелец Connection использует local с anonymous() на loopback либо secure с session(), HTTPS и mTLS. При смене профиля закрыть соединение, удалить данные и игнорировать поздние ответы. При переподключении восстанавливать только чтение. Обновлять discovery по изменениям списка модулей. Для Watch хранить один снимок в QueryClient по ключу §8, считать наблюдателей, обрабатывать bigint без округления, исключить фоновые refetch и повтор записей.
- [ ] GREEN — повторить Vitest, `make ui-dev` на 32782 с изолированным API. Проверить в браузере Default и переключение между двумя серверами без утечки данных. Коммит `Share authenticated watches within one server and profile`.

### Task W3. Playground и воспроизводимые сценарии

**Зависит от W2.** Создать `ui/playground/{index.html,main.tsx,transport.ts,scenarios.ts,controls.tsx,playwright.config.ts}`, `ui/e2e/playground.spec.ts`. Обновить `ui/package.json`, `ui/README.md`, `ui/mockup/concepts/{check,agent-check}.mjs` и `Makefile`. Вход — общий provider W2. Выход — `createScenario(id:string):{client(serverId:string):RpcClient;reset():void}` с локальными событиями.

- [ ] RED — `npx --no-install playwright test -c ui/playground/playwright.config.ts ui/e2e/playground.spec.ts` для `resetWithoutNetwork`. Настроить testDir `../e2e`, testMatch для playground и workbench, webServer с `make ui-playground` из next/, порт 32781 и `reuseExistingServer:false`. Открыть `/playground?scenario=multiple-servers`, отключить B, сбросить, проверить `expect(rpcRequests).toEqual([])` для HTTP и WS. Сначала точка входа отсутствует.
- [ ] Подключить тот же Workbench через отдельный Vite entry на 32781. Подменить только соединение. Перенести макет на 32783. Добавить скрываемую панель, сценарии пустого Workspace, двух серверов, потери связи и несовместимости API. Сценарии сообщений добавляются вместе с экранами T. Сброс освобождает наблюдателей и таймеры.
- [ ] GREEN — повторить Playwright, `make ui-build`. Проверить отсутствие маркера сценария и импорта playground в production-бандле. Коммит `Run the real workbench against deterministic fixtures`.

### Task W4. Команды, Inspector и пользовательская раскладка

**Зависит от W3.** Создать `ui/runtime/commands.ts`, `ui/workbench/{palette,inspector,attention,settings}.tsx`, `ui/stories/workbench.stories.tsx`. Расширить ModuleContext регистрациями `commands.register({id,title,execute,when?})`, `search.register({id,title,search(query,{signal})})`, `attention.register({id,source})` с Dispose и `notifications.toast({type,message})`. Источник внимания передаёт актуальные элементы с ResourceRef.

- [ ] RED — `npx --no-install playwright test -c ui/playground/playwright.config.ts ui/e2e/workbench.spec.ts` с новым `focusAndStaleResults`. Проверить Ctrl/Cmd+K, устаревшие результаты после смены Workspace, отказ одного источника и `await expect(trigger).toBeFocused()` после Escape. Сначала отсутствует палитра.
- [ ] Реализовать §13, §16–19 на fixture-модулях Playground. Общий реестр для меню и кнопок, недавние ресурсы, поиск по кешу с отменой, переход по ResourceRef без подключения неизвестной цели, скрытие пустых секций, размеры и порядок панелей по §11. Удалять вклад и счётчик при dispose.
- [ ] GREEN — повторить Playwright на 320 и 1366 px, проверить клавиатуру, восстановление раскладки и `make ui-visual-check`. Коммит `Add contextual commands and persistent workbench layout`.

## Threads в Web

### Task T1. Список и создание сессии

**Зависит от W2.** В `ui/features/threads/` обновить `index.tsx`, создать `api.ts`, `{sidebar,create,threads.stories}.tsx`, `create.test.tsx`. Добавить `ui/playwright.config.ts`, `ui/e2e/{daemons.ts,threads.spec.ts}` и цель `make ui-e2e`. Вход — `useWorkspaceWatch(threadList,{})`, выход — `open(screen,{serverId,params:{id}})` после подтверждения create.

- [ ] RED — `npx --no-install vitest run ui/features/threads/create.test.tsx`. В `createsOnSelectedServer` выбрать B, задать относительный путь и проверить `expect(createB).not.toHaveBeenCalled()`. После исправления пути проверить точные аргументы B, ноль вызовов A и send. В `sameIdTwoServers` оставить обе строки и открыть правильную. Проверить поздний inspect от A, недоступность B и пустой список.
- [ ] Описать типизированные операции W2 из `@tariboy/core-client`. Показать сервер, каталог, название, состояние. `core.harness.list({})` и `inspect({name,cwd,mode:'session',model})` определяют доступность и поля. Разрешить ввод model и effort с подсказками. Недавние абсолютные пути хранить по серверу и профилю. Проверку существования выполняет сервер. При отказе сохранить форму и показать причину рядом с полем.
- [ ] `core.thread.create(params:CoreThreadCreateParams)` использует pending, без повторного submit. До S5a опускать permission_mode. При наличии унифицированного контракта предлагать ask при поддержке или требовать явный выбор, включая default для заглушки без ACP modes. Сохранить выбор при валидном повторном inspect.
- [ ] В `make ui-e2e` собрать core и UI, затем запустить Playwright с `-c ui/playwright.config.ts`. На этапе T1 запускать только `threads.spec.ts`, свой webServer на свободном loopback-порту из `ui/out` с fallback для /w/* и без повторного использования. По образцу `sdk/typescript/daemon.test.ts` поднять два временных tariboyd local со своим allowed-origins для UI. По `scripts/threads-test.py` изолировать HOME, base, runtime, cwd и PATH с `core/internal/testdata/opencode`, без реальных ключей и моделей. В finally удалить созданные треды до остановки процессов.
- [ ] GREEN — повторить Vitest, `make build-core ui-build && npx --no-install playwright test -c ui/playwright.config.ts -g createsOnB`. Проверить регистрацию на B через SDK, пустой A и отсутствие генерации. Коммит `Create and open threads on a selected server`.

### Task T2. Живой разговор, Send и Cancel

**Зависит от T1.** Создать `libs/conversation/{package.json,src/index.ts,src/store.ts,src/store.test.ts}`, `ui/features/threads/{source.ts,conversation.tsx,conversation.stories.tsx}`. Обновить lock, `ui/package.json`, регистрацию Threads, api.ts и threads.spec.ts. Вход — `useConversation(ref,source)`, выход — упорядоченные ID, items, activeTurn, permissions и состояние чтения.

- [ ] RED — `npx --no-install vitest run libs/conversation/src/store.test.ts`. В `eventBeforeAck` дать delta до ACK и задержать history. Проверить сохранность delta и `expect(unsubscribe).toHaveBeenCalledTimes(1)` после ухода двух наблюдателей, включая уход до ACK. Проверить два отдельных одинаковых сообщения.
- [ ] Через `createCoreClient(useRpcClient(serverId)).core.thread` сначала подключить `watchEvents({id},onBatch,onError)`, затем get и доступную history. Вести Store по серверу, профилю и ресурсу. Обновлять изменённый элемент, объединять текст до кадра, безопасно отображать Markdown и блоки кода без исполнения HTML, показывать tool calls, ожидание решения и ошибки. После ухода последнего наблюдателя закрывать поток, оставлять генерацию и list.watch.
- [ ] Send сразу вызывает `send({id,text})`, включая повторный ввод при поддержке harness. Показывать pending вне истории, явный отказ или неопределённый исход, без очереди и автоповтора. Cancel передаёт `{id,run_id,request_id}` текущего turn. Учитывать IME и Shift+Enter.
- [ ] GREEN — повторить Vitest, `make ui-build && npx --no-install playwright test -c ui/playwright.config.ts -g sendAndCancel`. На заглушке увидеть begin и запрос, уйти, вернуться, отменить и дождаться ready. Ответить на запрос из второго клиента до появления карточек T4. Проверить завершённый ответ, отказ и сохранность нового ввода. Коммит `Stream session conversations and cancel the current turn`.

### Task T3a. Возврат в разговор и восстановление потока

**Зависит от T2 и W3.** Создать `libs/conversation/src/{reconcile,cache,reconcile.test}.ts`. Обновить экспорты, source, store и `ui/playground/scenarios.ts`. Использовать текущий `watchEvents` с `run_id` и `after`. Восстановление не требует общего Stream, постоянного профиля или корреляции Send.

- [ ] RED — `npx --no-install vitest run libs/conversation/src/reconcile.test.ts`. В `resumeAfterGap` проверить `expect(resume).toMatchObject({run_id:'r1',after:9007199254740993n})`, дубли пакетов, смену запуска и поздний history от r1. В `historyUnavailable` проверить видимое предупреждение и отсутствие запуска выгруженной сессии.
- [ ] Применять курсор только в пределах запуска. При gap обновлять get и доступную историю с буферизацией событий. Сопоставлять по session, run, запросу и ID элемента. Не терять свежие сообщения из-за отстающей истории. Отмечать неполную историю. Ограничить кеш по байтам с вытеснением старых неактивных записей.
- [ ] GREEN — повторить Vitest и `npx --no-install playwright test -c ui/playground/playwright.config.ts -g readingPosition` в расширенном playground.spec.ts. Проверить позицию, раскрытия, индикатор новых сообщений, следование за выводом только внизу. Повторить обрыв соединения с daemon в R1. Коммит `Resume conversations without overwriting live events`.

### Task T3b. Черновики и сверка отправки

**Зависит от T3a, S1b и S4.** Создать `ui/runtime/drafts.ts`, `ui/features/threads/{delivery,delivery.test}.ts`, расширить server preferences W2, Conversation и сценарии Playground. `send({id,text,client_request_id})` получает новый ID для каждой явной отправки. Событие user и ответ связываются через S4.

- [ ] RED — `npx --no-install vitest run ui/features/threads/delivery.test.ts`. В `ackAfterTyping` перебрать оба порядка ACK и user, проверить `expect(items).toHaveLength(1)` и неизменность следующего ввода. В `disconnectAfterWrite` проверить единственный вызов send даже после reconnect. В `draftIsolation` сменить principal и installation при том же URL и thread ID.
- [ ] После подтверждения daemon.identity сохранять черновики в IndexedDB по UI origin, serverId, installation_id, principal_id и thread ID. До подтверждения оставить в памяти. Проверить reload, рестарт, очистку при выходе и удалении, недоступность хранилища и вытеснение истории.
- [ ] Очищать поле при отправке, удерживать отправленный текст отдельно. Реализовать Sending…, Failed to send с Retry и Edit, Delivery status unknown со сверкой после восстановления. Не считать ID гарантией дедупликации сервером.
- [ ] GREEN — повторить Vitest и `make ui-e2e`, добавив reload и смену сервера в threads.spec.ts. Коммит `Isolate thread drafts and reconcile message delivery`.

### Task T4. Действия, разрешения и операции

**Зависит от T3b, W4 и S5b.** Создать `ui/features/threads/{commands.ts,permissions.tsx,settings.tsx,permissions.test.tsx}`, `ui/features/operations/index.tsx`. Обновить регистрацию, create, sidebar, Conversation, stories и оба набора браузерных тестов.

- [ ] RED — `npx --no-install vitest run ui/features/threads/permissions.test.tsx`. В `respondOnce` проверить `expect(respond).toHaveBeenCalledWith({id,permission:event.PermissionID,choice:option.id})`. В `resolvedElsewhere` убрать запрос из permissions, проверить отсутствие кнопок и выдуманного результата.
- [ ] Показывать безопасный Detail и настоящие варианты Options с областью действия. При отсутствии описания явно указать это. Отвечать по одному через confirmed. Блокировать при потере связи или pending. При устаревшем решении перечитать состояние. Когда карточка скрыта прокруткой, показать компактный вариант над Composer.
- [ ] Подключить команды, поиск, Inspector и Attention W4. Статусы и счётчики брать из list.watch без переключения фокуса. Добавить optimistic rename с откатом, частичное обновление настроек по §21, unload и подтверждённое удаление. Для операций использовать daemon.operation.list, inspect.watch и logs с bigint, показывать доступные прогресс, код, подсказку и Request ID.
- [ ] GREEN — повторить Vitest, `make ui-e2e ui-visual-check`. На реальном daemon с заглушкой ответить из второго клиента. В Playground проверить несколько запросов и одинаковые ID на A и B. На 320 и 1366 px проверить фокус, длинные пути, клавиатуру и состояние offline. Коммит `Resolve thread permissions and expose contextual actions`.

## S. Клиенты, подписки и сессии

Первая поставка Threads использует существующие `core.thread.list.watch` и `core.thread.watchEvents`. S2 и S3 нужны для расширения API модулей. Изменения общих файлов интегрируем по правилам графа. Тесты адаптеров S5a независимы от S1. Перед интеграцией каждого PR с изменением RPC после rebase выполняем из `next/` следующий цикл.

```sh
go generate ./internal/cli/remote
make generate-clients
make clients-check
```

Проверяем diff контрактов, версий API, документации и обоих SDK. Повторная генерация оставляет diff неизменным. Все тесты транспорта используют изолированный сервер.

### Task S1. Независимые SDK у владельцев API · после F1

- [ ] **RED.** В `internal/clientgen/clients_test.go` добавить `TestOwnerPackages`, в `sdk/typescript/clients.types.ts` импортировать `createCoreClient, version` из `@tariboy/core-client` и клиент Tasks из `@tariboy/tasks-client`. Проверить границу полномочий.

```ts
declare const rpc: RpcClient
createCoreClient(rpc).core.thread.list({})
// @ts-expect-error only the host controls the connection
rpc.close()
```

- [ ] `go test ./internal/clientgen -run TestOwnerPackages` должен показать прежний импорт или зависимость от полного Connection. Проверить отрицательный TS-тест после добавления пакетов.
- [ ] В `scripts/generate-clients.sh`, `cmd/clientgen/main.go` и `internal/clientgen/{clients,generate}.go` разделить выходы. Core и HTTP остаются в `sdk/{go,typescript}/<api>`, остальные получают `modules/<name>/sdk/{go/client.go,typescript/client.ts}` рядом с `api/openrpc.json`. Сохранить автономную генерацию всего набора до записи, защиту ручных файлов и проверку лишних выходов.
- [ ] Перенести `sdk/typescript/runtime.ts` в `client/runtime.ts` внутри того же каталога. Экспортировать из `@tariboy/client` тип `RpcClient = Pick<Connection,'call'|'watch'|'watchThread'>`. Генерировать `createCoreClient(c: RpcClient)`, `version` и аналогичные фабрики модулей. HTTP оставляем хосту. Добавить отдельные `package.json`, exports и workspace-зависимости для транспорта, Core, HTTP и каждого владельца. В Go отдельно генерировать узкий клиент приватного канала по доступным peer-методам из `core/services.go`. Проверить, что операторские методы отсутствуют и сервер по-прежнему проверяет grant и версию.
- [ ] Обновить `Makefile`, TS-тесты SDK, `scripts/{browser-client-test,echo-test}.sh`, `scripts/testdata/sdk-consumer` и зависимости Go. **GREEN.** `go test ./internal/clientgen ./modules/tasks/sdk/go ./modules/echo/sdk/go` и цикл генерации проходят. Потребитель вне go.work собирается с `GOWORK=off`, отключённый Tasks даёт `sdk.ErrIncompatible`, TS сохраняет bigint.
- [ ] Коммит `refactor(sdk): generate independent clients alongside API owners`.

### Task S2. Динамический Watch модулей · после S1 и H1

- [ ] **RED.** В `internal/daemon/transport/watch_test.go` добавить `TestProviderWatchLifecycle`. Запустить `go test ./internal/daemon/transport -run TestProviderWatchLifecycle`. Сейчас динамического метода нет в статической карте. Тестовый провайдер меняет данные во время первого чтения. После второго снимка отключить провайдера.

```go
if got := snapshots(); !slices.Equal(got, []int{1, 2}) { t.Fatal(got) }
if !coreWatchAlive() || activeProviderWatches() != 0 { t.Fatal("watch isolation") }
```

- [ ] В `libs/moduleproto/manifest.go` и `core/internal/module/host.go` объявить обязательные и опциональные версии API. Проверять major и минимальный minor независимо от grants. В тесте `TestAPIDependencies` проверить обратный порядок запуска, цикл обязательных зависимостей с явной диагностикой, отключение и возвращение провайдера. Обновлять discovery без перезапуска клиента. Отсутствие необязательной зависимости отключает только её интеграцию.
- [ ] В `libs/rpckit/registry.go`, `libs/moduleproto/contract.go`, `internal/contract/openrpc.go` объявлять `watch: {events: string[]}` для явно наблюдаемых чтений. Неверные, пустые и чужие события отвергать. В `modules/tasks/{contract,delivery}.go` сверить публикацию при каждом изменении выбранного списка, включая перемещение между очередями. Для переноса DEV → OPS проверить обновление карточки, обоих списков и общего списка. Допустимо перечитать все связанные выборки и выдать только изменённые результаты.
- [ ] В `internal/daemon/server.go` и `internal/daemon/transport/{server,documents,watch}.go` разрешать метод у активного владельца. Подписаться перед первым вызовом, объединять сигналы, перечитывать с исходными параметрами и проверкой прав, версии и поколения владельца. Отправлять изменившийся результат. При переполнении восстановить подписку и перечитать. Остановка, отзыв прав или ошибка завершают только данную подписку по ID.
- [ ] В `libs/rpckit/sdk/watch.go`, TS runtime и `internal/clientgen/{clients,validate}.go` дать `method.watch(params,onData,onError) → Promise<unsubscribe>` и эквивалент Go. Обработать данные до ACK, разделять одну подписку внутри подключения и снимать после последнего клиента. В W2 оставить кеш представления QueryClient, без второго реестра сетевых подписок. **GREEN.** `go test -race ./internal/daemon/transport ./libs/rpckit/... ./modules/tasks/...` и цикл генерации проходят, повторное подключение получает свежий снимок без второго HTTP-запроса.
- [ ] Коммит `feat(rpc): support watches owned by active modules`.

### Task S3. Типизированные Stream · после S2 и W2

- [ ] **RED.** Добавить `TestStreamResume` в `internal/daemon/transport/stream_test.go` и тест в `sdk/typescript/runtime.test.ts`. `go test ./internal/daemon/transport -run TestStreamResume` сначала не находит общий обработчик потока. Тестовый источник публикует событие перед обрывом.

```ts
assert.equal(resumed.after, 9007199254740993n)
assert.equal(writes, 1)
assert.deepEqual(endings, ['complete', 'error', 'unsubscribe'])
```

- [ ] Расширить контракт, discovery и генератор из S2 метаданными `stream: {mode, eventSchema}`. Добавить в `libs/rpckit` типизированный источник и ограниченный буфер, в `internal/daemon/transport/stream.go` маршрутизацию через общий WS. В `libs/rpckit/sdk` и TS добавить `method.stream(params,{generation,after},onBatch,onEnd) → Promise<unsubscribe>`. Пакет содержит `subscription_id, generation, seq, events, gap`. Позиция продвигается после обработки. Переподключение к live даёт только новые события, buffered и persistent читают с курсора в пределах буфера или журнала владельца.
- [ ] Добавить `stream` в фасад `RpcClient` S1. В `libs/ui-sdk/src/stream.ts` и `ui/runtime/streams.ts` реализовать `useStream(source,params,{serverId})`. Возвращать состояние и курсор последнего применённого пакета. В `ui/runtime/streams.test.tsx` проверить два наблюдателя, уход до подтверждения, закрытие после последнего и отсутствие доступа к login и close.
- [ ] В `internal/daemon/transport/threads.go` сохранить `watchEvents({id,run_id?,after?},onData,onError)` поверх buffered с поколением `run_id`. **GREEN.** `go test -race ./libs/rpckit/... ./internal/daemon/transport` и цикл генерации проходят для трёх режимов, разрыва, смены поколения, истечения курсора и независимого закрытия потоков. История остаётся у источника.
- [ ] Коммит `feat(rpc): generate resumable typed event streams`.

### Task S4. Подтверждение отправки · после S1

- [ ] **RED.** В `core/threads_test.go` добавить `TestThreadSendCorrelation` с двумя одинаковыми текстами, разными ID и событием до ответа. `go test ./core -run TestThreadSendCorrelation` выявляет потерю ID.

```go
if ack.ClientRequestID != "a" || first.ClientRequestID != "a" ||
    second.ClientRequestID != "b" { t.Fatal("wrong send correlation") }
```

- [ ] В `core/thread_commands.go` и `internal/api/threads.go` изменить `core.thread.send({id,text,client_request_id?}) → {client_request_id?}`. Провести поле через `core/threads.go`, `core/shim/session.go` и `libs/harnesskit/{session,codex,claude,acp}.go`. Связать ID с конкретным вводом до записи в harness. Сохранить нативные ID. Выдавать одно связанное событие `user`, в том числе при отсутствии нативного эха. Исключить сравнение по тексту и привязку всех вводов к одному turn.
- [ ] **GREEN.** `go test -race ./core/... ./libs/harnesskit/... ./internal/api` и цикл генерации проходят для обоих порядков ACK и события, старого вызова без ID, занятого harness и потери ACK. Нет повторной записи, очереди или гарантии дедупликации.
- [ ] Коммит `feat(threads): correlate send responses and events through the shim`.

### Task S5a. Единая политика доступа · после B0

- [ ] **RED.** В `libs/harnesskit/permissions_test.go` добавить `TestPermissionPolicy`, `TestNoImplicitFullAccess`. `go test ./libs/harnesskit -run 'PermissionPolicy|ImplicitFull'` выявляет опасные флаги запуска по умолчанию.

```go
for _, flag := range []string{"--yolo", "--dangerously-skip-permissions", "--force"} {
    if slices.Contains(args, flag) { t.Fatal(flag) }
}
```

- [ ] В `libs/harnesskit/{permissions,catalog,launch,discovery,codex,claude,acp}.go` реализовать `ResolvePermission(subject, requested, capabilities) (PermissionMode,error)`. В `Capabilities` объявлять только проверенные для версии и режима значения из `default, read-only, ask, accept-edits, auto-review, deny, full-access`. Явный default сохраняет родные настройки даже без ACP mode. Проверить `core/internal/testdata/opencode`. Для заглушки без поддержки ask указывать явный default в тестах создания. Если T1 уже в main, обновить его проверки выбора доступного режима в этом же PR. Для Codex проверить reviewer и ограниченный sandbox, для Claude различить acceptEdits и обход. Конфликт опций отклонять.
- [ ] В `core/{agent,agent_patch,prepare,threads,thread_commands}.go` при создании Thread выбирать ask, Agent — auto-review либо deny. При отсутствии поддержки требовать выбор. Повторно проверять итоговый объект после patch. До S5c не объявлять ask для автономной session. Убрать нативные значения из `internal/api/{commands,threads}.go` и `internal/cli/{tui_choices,tui_forms}.go`. Ошибка содержит значение, harness, режим и доступные варианты.
- [ ] **GREEN.** `go test ./libs/harnesskit/... ./core/... ./internal/api ./internal/cli/...` и цикл генерации проходят для session, exec и tmux, изменения одного поля и несовместимой смены harness.
- [ ] Коммит `feat(harnesskit): unify permission policy across launch modes`.

### Task S5b. Варианты ответа Threads · после S5a

- [ ] **RED.** В `core/thread_runtime_test.go` добавить `TestPendingPermissionChanges`. `go test ./core -run PendingPermissionChanges` должен выявить пропуск обновления при неизменном статусе. Ответить на один из двух запросов из второй сессии.

```go
if len(pending) != 1 || pending[0].PermissionID != "b" { t.Fatal(pending) }
```

- [ ] В `libs/harnesskit/{session,codex,claude,acp,tool_details}.go` передавать `Event{PermissionID,Category,Detail,Options}`, `Options[] = {id,label,decision,scope}`. Возвращать реальные варианты с английскими названиями и очищенными подробностями. Проверять ID запроса и выбранный вариант перед преобразованием в нативный ответ. В `core/thread_runtime.go` отслеживать изменение ожидающих ID, исключить подробности из постоянных уведомлений.
- [ ] Сохранить операторский `core.thread.respond({id,permission,choice})` в `internal/api/threads.go`. Обновить CLI/TUI. **GREEN.** `go test -race ./libs/harnesskit/... ./core/... ./internal/api ./internal/cli/...` и цикл генерации проходят. Устаревший ответ отвергнут, повторное чтение актуально, секреты отсутствуют, нет выдуманных вариантов.
- [ ] Коммит `feat(threads): expose typed pending permission decisions`.

### Task S5c. Отдельное продолжение после первой поставки · Agent session

- [ ] **RED.** `go test ./core/shim -run TestIterationAskWaits` воспроизводит немедленный отказ вместо ожидания. Проверить `if answeredBeforeOperator { t.Fatal("premature response") }`.
- [ ] В `core/{shim/iteration_session,shim/session,iteration_session}.go` разрешить ожидание ask до решения, остановки или общего timeout итерации. Для auto-review отклонять оставшийся запрос. Добавить операторский `core.iteration.respond({id,permission,choice})` в `internal/api/core.go`, транспорт, CLI и `internal/cli/tui_actions.go`. Открыть возможность в Capabilities после реализации.
- [ ] **GREEN.** `go test -race ./core/... ./internal/api ./internal/cli/...` и цикл генерации подтверждают ожидание, отмену и отказ для завершённой итерации. Коммит `feat(agents): handle session approvals within the iteration timeout`.

## H. Пакеты, UI Host и подключаемые интерфейсы

### Task H1. Объявленные ресурсы и приватный каталог

Можно начать сразу. Объединение изменений `libs/moduleproto`, `core/modules.go` и генерацию снимков согласовать с S1/S2. После ребейза регенерировать из итоговой схемы.

- [ ] В `libs/moduleproto/assets_test.go`, `core/internal/module/assets_test.go` и `core/module_assets_test.go` добавить `TestAssetsPaths`, `TestAssetsDigest`, `TestAssetsGrant`. Проверить вложенный симлинк, FIFO, лишний файл, замену байтов после preview, прерванную установку, сохранность соседнего data, отзыв разрешения и пакет без бинарника. Ключевые проверки — `if before == after { t.Fatal("asset mutation missed") }` и `if info.Running || !info.Enabled { t.Fatal(info) }` для пакета только с ресурсами.
- [ ] RED — `go test ./libs/moduleproto/... ./core/... -run TestAssets` выявляет отказ в установке корректного пакета или отсутствие API.
- [ ] Расширить `libs/moduleproto/{manifest,package,assets}.go` и `core/internal/module/{package,assets,host}.go`. Вход — `Manifest.Assets map[string]string`, только соответствие имени ресурса и `assets/<имя>`. Разрешить пустой binary только при наличии ресурсов без программ, методов, событий, команд, инструментов и grants. Для таких пакетов enable/restart перепроверяет целостность без запуска процесса. Отключение отзывает публикацию. Проверять каждый компонент пути относительно открытого корня. К существующему digest после хешей программ добавлять отсортированные записи с однозначным кодированием пути и хешем скопированных байтов. Сохранить смещения CopyProgram и проверку при удалении.
- [ ] В `core/modules.go` зарегистрировать приватный `core.module.assets({kind})` через существующую проверку grants. Выход — `[]moduleproto.Asset` с полями `Name, Version, Dir, Digest string` только для включённых пакетов. Исключать повреждённый пакет с диагностикой. В SDK дать `ReadAssets(a Asset) (fs.FS, error)` для проверенного снимка файлов с совпадающим digest. Не передавать статику в RPC-кадре. Описать правила в `docs/docs/architecture/modules.mdx`.
- [ ] GREEN — повторить тесты, `make generate-clients && make clients-check`. Проверить, что приватные пути не появились в операторском API. Отдельный коммит `Validate and discover declared module assets`.

### Task H2. Файловая конфигурация и восстановление через CLI

После H1. Владение `libs/moduleproto/moduleconfig/` и локальными командами, без изменений схемы RPC.

- [ ] В `libs/moduleproto/moduleconfig/config_test.go` и `internal/cli/local/module_config_test.go` добавить `TestConfigAtomic`, `TestConfigOfflineRepair`. Проверить `if !bytes.Equal(before, afterFailedSet) { t.Fatal("lost config") }`, скрытие секрета в JSON, неизвестный ключ, симлинк, частичный set и edit испорченного YAML без работающего провайдера.
- [ ] RED — `go test ./libs/moduleproto/moduleconfig ./internal/cli/... -run TestConfig` падает на отсутствующем пакете или команде.
- [ ] В `libs/moduleproto/moduleconfig/config.go` реализовать `Load[T any](defaults T) (T, error)` для `TARIBOY_MODULE_DATA_DIR/config.yaml`. Модуль объявляет имена, типы, значения по умолчанию, секретные поля и ограничения в приватном для браузера ресурсе `assets/config/schema.json`. Клиент и модуль пользуются одной проверкой. Поддержать отсутствие файла, точные пути ошибок, приватный временный файл, атомарное переименование, сохранение неизвестного пользователю значения секрета при правке прочих полей.
- [ ] В `internal/cli/{catalog,cli}.go`, `internal/cli/local/module_config.go` подключить локальные `tariboy module config get|edit|validate NAME` и `set NAME KEY VALUE`. Разрешить только валидное имя установленного модуля, доступ к его схеме и data в пределах выбранного base. Секреты не показывать и не принимать через argv. Проверять файл до замены, сообщать о необходимости restart. Дополнить `docs/docs/modules/index.mdx`.
- [ ] GREEN — повторить тесты, включая CLI с отключённым модулем. Отдельный коммит `Manage module settings offline with validated atomic writes`.

### Task H3. Статический UI Host

После H2 и W1. Интерфейс с W2 фиксируется заранее. Общие файлы — `go.work`, `scripts/build-module.py`, `Makefile`.

- [ ] В `modules/ui/server_test.go` добавить `TestUIRoutes`, `TestUIAssetIsolation`. Для `httptest` проверить `GET /w/default/threads/new → 200 text/html`, `GET /_next/missing.js → 404`. Служебные пути, чужой digest, кодированный обход, config.yaml и исполняемые файлы никогда не отдают HTML приложения или содержимое запроса.
- [ ] RED — `go test ./modules/ui/... -run TestUI` выявляет отсутствие обработчика.
- [ ] Создать `modules/ui/{go.mod,go.sum,module.json,main.go,config.go,assets/config/schema.json,server.go}` и зарегистрировать модуль в `go.work`. `make build-module ui` собирает `ui/out/` через `make ui-build`, копирует как объявленные `assets/web/` и добавляет схему H2. Ресурс web доступен только самому хосту. Каталог подключаемых интерфейсов принимает исключительно `assets/ui/` других модулей. Команда сборки обычного Go-пакета без frontend по-прежнему обходится без npm. Исключить симлинки и устаревшие файлы. Сохранить `GOWORK=off` для сборки модуля.
- [ ] Запуск через `moduleproto.ServeWithClient`, отдельный listen с исходным `127.0.0.1:8080`. Освобождать listener при отмене. `newHandler(web fs.FS, cfg Config, client moduleproto.Client) http.Handler` обслуживает только GET/HEAD. Для экранов и корня отдавать index.html. `/ui/config` содержит только `{default_server?:{name,url,mode:'local'|'secure'}}`. Через H1 получать `/ui/modules` с массивом `{id,version,sdk,entry,styles?,apis:{required,optional},digest}` из проверенных `ui/manifest.json`. Без серверных путей, редиректов и кеширования каталога. По `/ui/modules/<id>/<digest>/…` отдавать только объявленные JS/CSS актуальной версии. Описать отдельный Origin для local и HTTPS для secure в `docs/docs/modules/ui.mdx`.
- [ ] GREEN — повторить тесты и `make build-module ui && make build-module tasks`. В `scripts/ui-host-test.sh` проверить установку через CLI в изоляции, отключение порта, смену listen после restart и отсутствие маршрутов статики в daemon. Отдельный коммит `Serve the static workbench from an optional UI module`.

### Task H4a. Общий React и независимая сборка

После W1 и S1. Согласовать изменения `package-lock.json` с W2. Прототип проверяется до подключения каталога H3.

- [ ] Создать `ui/host.playwright.config.ts` и `ui/e2e/shared-react.spec.ts`. В конфигурации явно выбрать тесты H4a, H4b и затем R1. Каждый тест запускает свой сервер на свободном loopback-порту и закрывает его в finally. Не зависеть от dev-сервера и конфигурации T1. Собрать внешний компонент в изолированном временном проекте из локальных npm-архивов публичных пакетов. Импортировать в статическую сборку W1. Проверить чтение SDK-контекста, `useState`, `await expect(button).toHaveText('Count 1')` после клика и отсутствие второй копии React, транспорта и дизайн-системы в модулях бандла.
- [ ] RED — `npx --no-install playwright test -c ui/host.playwright.config.ts ui/e2e/shared-react.spec.ts` выявляет отсутствие сборщика или общего контекста.
- [ ] В `libs/ui-build/{package.json,src/index.ts}` дать конфигурацию Vite `defineModuleBuild(): UserConfig`. Выпустить ESM-фабрику `create(shared: Shared): UiModule`. Проверить вариант с обёрткой IIFE на этапе сборки и внешними импортами через параметры фабрики. В `ui/runtime/modules/shared.ts` передать React, JSX runtime, React DOM, UI SDK, дизайн-систему и клиентский runtime. Не использовать eval, реестр window и загрузку зависимостей со сторонних URL.
- [ ] GREEN — повторить браузерный тест после `make ui-build`. При неудаче исправить связывание до H4b. Отдельный коммит `Build UI modules against host React and public SDKs`.

### Task H4b. Каталог и жизненный цикл на примере Echo

После H3, H4a, W2 и S2. Если используется команда W4, согласовать её регистрацию с владельцем W4.

- [ ] В `ui/e2e/ui-modules.spec.ts` использовать три изолированные цели. Хост A с UI Echo, серверы B и C с API. Проверить `expect(scriptOrigins).toEqual([hostA.origin])`, один экземпляр при смене Workspace, независимый вызов Echo на B и C, необязательный API, несовместимый SDK, отключение и повторное включение. Задержать импорт, сменить Workspace и удалить модуль из каталога до завершения импорта. Проверить отсутствие устаревшей регистрации и загрузок кода с B и C. Ошибка виджета не должна нарушать Threads.
- [ ] RED — `npx --no-install playwright test -c ui/host.playwright.config.ts ui/e2e/ui-modules.spec.ts` не находит экран Echo.
- [ ] В `modules/echo/ui/{package.json,vite.config.ts,src/index.tsx,manifest.json}` использовать только публичные пакеты и сгенерированный клиент Echo. Добавить экран и секцию. В `scripts/build-module.py` включать UI при его наличии. Поддержать отдельную контрольную сборку пакета только с UI без Go-процесса. Проверить и обновить вызовы сборки в `scripts/echo-test.sh`.
- [ ] В `ui/runtime/modules/loader.ts` реализовать `startModules(runtime: Runtime): Dispose`. Сверять каталог H3 при открытии и возвращении фокуса, периодически при видимой вкладке. Проверять SDK, ID, резервирование core и URL до импорта, проверять возвращённый ID перед `runtime.register(module)`. Применять ограничения API для каждой цели. При удалении освобождать CSS, подписки и регистрацию, отменять позднюю активацию. При смене digest предлагать перезагрузку. Сетевой сбой отличать от пустого каталога.
- [ ] GREEN — `make build-module echo` и повтор браузерного теста. Проверить неизменность файлов основной сборки и отсутствие импорта Echo в приложении. Отдельный коммит `Activate independent UI modules from one trusted host`.

## R. Проверки и готовность к поставке

### Task R1. Сквозная проверка от первого запуска до восстановления

После T4, H4b и S3. S5c не блокирует Threads. Координатор владеет `Makefile`, `../.github/workflows/next.yml` и `docs/docs/development.mdx`.

- [ ] В `ui/e2e/workspace.spec.ts` добавить `isolatesHostsAndRecovers`. Поднять UI Host A, изолированные API B и C с совпадающими ID тредов и управляемым harness. Выбрать B, отправить текст, потерять подтверждение, сменить Workspace и вернуться. Проверить `expect([sendsB,sendsC]).toEqual([1,0])`, восстановление ответа без дубля, разрешение из другого клиента и доступность C при отказе B. Повторить с клавиатурой на 320 px и desktop, снять скриншоты, сверить вручную с §29.
- [ ] Добавить в `make ui-e2e` к тестам T1 отдельные запуски с `-c ui/playground/playwright.config.ts` и `-c ui/host.playwright.config.ts`. Проверить авторизацию secure на изолированном TLS с тестовым сертификатом и отзывом сессии, отказ для чужого Origin. Воспроизвести лимиты 16 подписок, 32 RPC и 1 МиБ, проверить диагностируемый отказ без потери соседних подписок. Пройти матрицу §29, включая фильтрацию ста тредов. Зафиксировать результаты по средам и повторить визуальную проверку после исправлений.
- [ ] RED — `make ui-e2e` сначала должен обнаружить пробел интеграции. Если всё уже работает, убедиться, что подмена ответа C данными B ломает проверку, снять подмену.
- [ ] Разделить существующий `next-check` на Backend, SDK, Frontend, Visual с общей итоговой проверкой. Сохранить матрицу `make full-check` без пропусков. Backend запускает проверки Go, границ, интеграции, smoke, установки и обновления. SDK проверяет генерацию и `scripts/browser-client-test.sh`. Frontend проверяет импорты, типы, формат, lint, тесты, production build. Visual запускает Storybook, axe и E2E через Chromium. Для job с npm использовать Node 24, общий lock, одну установку. Для тестов демона собрать бинарники и установить tmux. Публиковать только очищенные снимки тестовых данных.
- [ ] GREEN — `make full-check`, включая `ui-visual-check` и `ui-e2e` по одному разу, все проверки успешны. Коммит `Gate the web workbench with isolated browser and SDK checks`.

### Task R2. Проверяемый релизный комплект с отдельным UI

После R1. Подготовить поставку без смены версии, создания тега и отправки релиза.

- [ ] В `scripts/release-test.sh` и новом `scripts/ui-release-test.py` проверить `assert len(core_sums)==4 and len(ui_sums)==2 and len(files)==8`. Тестировать неверные архитектуру и версию, лишний файл, симлинк, выход из каталога, заменённый JS и отсутствие UI одного runner. В заглушке gh сохранить сценарии 502, starter, конфликт и возобновление, сверять имена вместо зависимости от порядка загрузки.
- [ ] RED — `make build && make build-module ui && bash scripts/release-test.sh bin` падает на отсутствии независимого комплекта UI.
- [ ] Оставить `scripts/release.py` с пятью файлами ядра и четырьмя строками SHA256SUMS для `scripts/install.sh`. В `../.github/workflows/next-release.yml` оба native runner отдельно собирают `tariboy-ui_<version>_linux-<arch>.tar.gz` из H3, устанавливают его в тестовый демон и проверяют раздачу без Node. Скачать пары архивов ядра и UI в разные каталоги. После генерации пяти файлов добавить два UI-архива и `UI-SHA256SUMS`.
- [ ] В `scripts/ui-release.py` реализовать `verify(directory: Path, version: str, commit: str) -> None`. До первой записи в GitHub проверить точные составы, размеры, хеши, тег, commit, безопасные пути архива, права и ELF-архитектуру, манифест и наличие `assets/web/index.html`. В `scripts/publish-release.sh` проверять восемь файлов и соответствие draft перед PATCH. Обновить `docs/docs/modules/ui.mdx`.
- [ ] GREEN — `make full-check` с тестовыми архивами обеих архитектур, локальными gh/curl и временными HOME. Для второй архитектуры UI собрать Go-бинарник кросс-компиляцией, исполнять только родной. Заглушку gh запускать на копии из восьми файлов, тест повторного вызова release.py сохраняет изолированный каталог из пяти. Проверить прежний install/update ядра. Коммит `Package and verify optional UI archives independently of core`.

## Выпуск и развёртывание по поручению пользователя

- [ ] После R2 и S5c сверить объединённый код с исходными решениями, выполнить независимое ревью и исправить существенные замечания. Выбрать следующий minor от актуального main. Для 0.919.0 следующим будет 0.920.0.
- [ ] В отдельном release worktree обновить версии опубликованных зависимостей Go, проверить сборку потребителя через `bash scripts/core-consumer-test.sh --published-deps`. Изменить версию через `scripts/set-version.sh`. Запустить `make full-check`, сверить версии бинарников и проверить diff. Дождаться CI релизного PR, влить через rebase.
- [ ] На проверенном коммите main создать тег `next-vX.Y.Z`, дождаться успешного Next server release и проверить опубликованные файлы, архитектуру и контрольные суммы. Проверить установку в изоляции.
- [ ] Перед развёртыванием зафиксировать текущую версию, параметры запуска и путь возврата. Обновить установленный next штатным способом, сохранить данные и настройки доступа. Установить модуль UI из релиза, настроить локальную раздачу на свободном порту и точный разрешённый Origin. Проверить версию, статус, доступность интерфейса и подключение. Не использовать рабочие данные для тестовых записей. При сбое вернуть прежнюю рабочую версию и настройки.
