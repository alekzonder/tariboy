# New Thread Form Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Восстанавливать последний harness и его model, effort и permission mode в форме создания треда независимо в Web UI и TUI.

**Architecture:** Обе веб-формы используют один React-хук и профильное хранилище IndexedDB через UI SDK. TUI сохраняет отдельный файл для каждого контекста и подтверждённого профиля. Оба клиента проверяют доступность сохранённых настроек через существующие RPC.

**Tech Stack:** Go 1.26.3+, Bubble Tea v2, Node.js 24, npm workspaces, React 19, TypeScript, IndexedDB, Vitest, Testing Library, Playwright.

**Spec:** [new-thread-form](specs/new-thread-form/spec.md) · [Design](design.md) · [OpenSpec tasks](tasks.md)

## Global Constraints

- Команды и пути относятся к `next/`. Перед работой прочитать `AGENTS.md`, `README.md`, `docs/docs/development.mdx`, для Web ещё `ui/AGENTS.md` и `ui/README.md`. Текст интерфейса на английском.
- Сохранять `harness` и отдельно по каждому harness только `model`, `effort`, `permission_mode`. Запись при принятии значения, включая очистку. Отмена формы и отказ сервера её не откатывают.
- Отсутствие политики сохраняет штатное поведение. Явный `default` отличается от пустого значения. Поддерживаемый `full-access` восстанавливать только из явного выбора того же профиля и показывать до создания.
- Не менять daemon, RPC, схемы, зависимости, поведение черновиков, существующих тредов, fork, агентов и обычного CLI. Работа без подтверждённой идентичности ограничена памятью текущего соединения.
- Исключить живые каталоги и порт 9990. Для каждого тестового запуска выделить приватные порты, чистый браузерный профиль и отдельное окружение. Перед каждым коммитом проверить полный diff и `git diff --cached --check`.

```bash
export GOCACHE="$(go env GOCACHE)" GOMODCACHE="$(go env GOMODCACHE)"
sandbox=$(mktemp -d /tmp/tb-plan.XXXXXXXX)
export HOME="$sandbox" XDG_CONFIG_HOME="$sandbox/config"
export TARIBOY_BASE_DIR="$sandbox/data" TARIBOY_RUNTIME_DIR="$sandbox/run"
unset TARIBOY_CONFIG TARIBOY_RPC_URL TARIBOY_CONTEXT TARIBOY_TOKEN TARIBOY_URL
make npm-deps
```

## Review Focus

- Правка до завершения чтения сохраняет новое значение и остальные harness (W1).
- Поздний ответ после смены профиля не возвращает чужой `full-access` (W1, T2).
- Очистка effort и отмена ввода модели дают разные результаты после перезапуска (W2, T2).
- Смена каталога или режима во время проверки разрешений блокирует отправку с устаревшими правами (W2, T2).
- В TUI явные пустые поля имеют приоритет, а восстановленная форма остаётся чистой и передаёт значения при отправке (T2).

---

## File structure

| Этап | Ответственность | tasks.md |
| --- | --- | --- |
| W1 | `ui/runtime/`, запись с учётом уже сохранённого профиля | 1.2 |
| W2 | `ui/features/threads/`, обе формы, `ui/e2e/` и руководство | 1.1, 1.3–1.5 |
| T1 | `internal/cli/tui_thread_preferences.go`, приватное хранилище | 2.1 |
| T2 | `internal/cli/tui_*.go`, события формы, проверка прав и руководство | 2.2–2.4 |
| Integration | Проверка обоих клиентов на одном сервере | 3.1–3.2 |

Цепочки W1 → W2 и T1 → T2 независимы. Обе завершаются общей проверкой. Изолированная среда нужна для тестов. Коммиты выполнять в обычном окружении разработчика.

### Task 1: W1. Изоляция и обновление профиля

**Files:** Изменить `ui/runtime/drafts.ts`, `ui/runtime/preferences.ts`, `ui/runtime/workspaces.ts`. Тесты в `ui/runtime/drafts.test.tsx` и `ui/runtime/workspaces.test.tsx`.

**Interfaces:** Использовать `createPreferences`, `currentProfile(id)?.scope` и `usePreference<string>(key, "", {scope: "server", serverId, draft: true})`. Сохранить возвращаемую пару `[string, Dispatch<SetStateAction<string>>]`. Для функционального обновления добавить в `drafts.ts` внутренний экспорт `updateDraft(key: string[], change: (previous: string) => string): Promise<string>`.

- [ ] **1. Написать падающие тесты.** В `drafts.test.tsx` параметризовать `fixture` для строки `newThreadSettings/v1`. Отложить `readDraft` через `Promise.withResolvers`. На этапе GREEN подменить `updateDraft` операцией над `saved`. Сохранить старый callback, войти как bob, затем завершить чтение alice с сохранённым `full-access`. В `workspaces.test.tsx` добавить `import * as db from "./drafts"` и `vi.spyOn(db, "clearDrafts").mockResolvedValue(undefined)`, задать регистрацию A через `localStorage` и `createWorkspaces()` без options, проверить удаление и замену адреса с тем же ID. В режиме фикстур с options запись на диск отключена.

```ts
// "early functional edit preserves the other harness" — исходно у claude effort high
expect(JSON.parse(value()).harnesses).toEqual({claude: {effort: "high"}, codex: {model: "custom-v2"}})
// "stale profile cannot restore or write" — после старого setter и ответа
expect(value()).toBe("")
expect([...saved.keys()].some(k => JSON.parse(k)[4] === "bob")).toBe(false)
// "forget and address replacement clear only the old prefix"
expect(db.clearDrafts).toHaveBeenCalledWith([location.origin, "A", servers[0].url])
```

- [ ] **2. RED.** `npm test -- ui/runtime/drafts.test.tsx ui/runtime/workspaces.test.tsx`. В исходной реализации ранняя запись стирает настройки claude.
- [ ] **3. Реализовать обновление.** В одной транзакции IndexedDB `readwrite` прочитать строку, применить чистую функцию к ней или `""` и сохранить результат. Возвращать результат после commit. В `preferences.ts` применить функцию сразу в памяти и использовать эту транзакцию для функциональных обновлений постоянных строк. Учитывать порядок обновлений и текущий профиль при возврате. Прямая запись текста и очистка черновиков сохраняют прежнюю семантику.
- [ ] **4. Проверить отказ записи.** В `drafts.test.tsx` добавить `"quota keeps current selection"` с отклонённым Promise. Проверить `expect(value()).toContain("custom-v2")` и наличие предупреждения без содержимого. В `workspaces.ts` уточнить предупреждение о хранении черновиков и настроек. При отсутствии scope сохранить прежний режим работы в памяти.
- [ ] **5. GREEN.** Повторить команду шага 2. Ожидать PASS, включая старые проверки logout, отзыва доступа, отсутствующей идентичности и очистки черновика.
- [ ] **6. Commit.**

```bash
git add ui/runtime/{drafts.ts,preferences.ts,workspaces.ts,drafts.test.tsx,workspaces.test.tsx}
git diff --cached --check && git commit -F - <<'MSG'
Preserve early profile preference edits across browser storage reads
MSG
```

### Task 2: W2. Выбор в обеих формах

**Files:** Создать `ui/features/threads/new-thread-settings.ts`. Изменить `ui/features/threads/{launch,session,create}.tsx` и `ui/features/threads/session.test.tsx`, `ui/e2e/threads.spec.ts`, `ui/README.md`.

**Interfaces:** W1 предоставляет функциональный setter. Новый файл экспортирует `useNewThreadSettings(serverId: string): NewThreadSettings`. Тип `NewThreadSettings` содержит `lastHarness?: string`, `harnesses: Record<string, Partial<Record<"model" | "effort" | "permission_mode", string>>>` и `accept(harness: string, field?: "model" | "effort" | "permission_mode", value?: string): void`. В `SessionProps` и props `Fields` добавить `preferences?: NewThreadSettings` только для создания.

- [ ] **1. RED-тесты.** В `setup` передавать между монтированиями `saved: Map<string, unknown>`, поддержать функциональные обновления в подмене `usePreference`. Задать `mutate` аргумент типа `CoreThreadCreateParams` для проверок `mock.calls`. Прогнать `Launch` и `CreateThread` с теми же данными. Задать local режим read-only, для remote выбрать custom-v2, high, full-access. Переключиться на local и обратно. Проверить отмену до отправки, отказ mutate, повторное открытие и другую директорию.

```ts
// "restores accepted choices after discard and rejection"
expect(button(/^Permissions:/).textContent).toContain("Full access")
expect(mutate).not.toHaveBeenCalled() // до первого submit
expect(mutate).toHaveBeenCalledWith({cwd: "/other", harness: "remote", model: "custom-v2", effort: "high", permission_mode: "full-access"})
// "cancel model and clear effort" — после повторного открытия и создания
expect(mutate.mock.calls.at(-1)?.[0]).toMatchObject({model: "custom-v2"})
expect(mutate.mock.calls.at(-1)?.[0]).not.toHaveProperty("effort")
// "stale inspection cannot enable creation" — отдельно пустой и заполненный composer
expect(button("Create empty thread").disabled).toBe(true)
expect(button("Start thread and send").disabled).toBe(true)
// "unsupported saved permission requires a choice" — новый ответ содержит только ask
expect(button(/^Permissions:/).textContent).toContain("Choose permissions")
expect(mutate).not.toHaveBeenCalled()
```

- [ ] **2. RED.** `npm test -- ui/features/threads/session.test.tsx`. Ожидать сброс на local и отсутствие пользовательских полей. В `setup` уточнить тип `useRead` для вызовов без `params.model`, дать каждому сценарию свою карту. Для `CreateThread` проверять значения через `screen.getByLabelText` и кнопку `Create thread`.
- [ ] **3. Добавить браузерный тест.** В `"remembers Default on B without creating"` использовать `async ({ page, servers: {a, b, origin} })` и подключение B из `createsOnB`. Выбрать Default на B, перезагрузить страницу, снова выбрать каталог B, затем A. На каждом сервере дождаться завершения проверки каталога. Применить проверки последовательно на соответствующих серверах.

```ts
await expect(page.getByRole("button", {name: "Permissions: Default"})).toBeVisible()
expect((await b.thread.list({})) ?? []).toHaveLength(0)
await expect(page.getByRole("button", {name: "Permissions: Choose permissions"})).toBeVisible()
expect((await a.thread.list({})) ?? []).toHaveLength(0)
```

- [ ] **4. RED на исходном UI.** Выполнить `make chromium ui-build build-core` и `TARIBOY_BROWSER_BIN="$PWD/bin" npx --no-install playwright test -c ui/playwright.config.ts -g 'remembers Default'`. Ожидать Choose permissions после reload на B.
- [ ] **5. Реализовать хук.** Использовать ключ `newThreadSettings/v1` и обновлять ровно выбранное поле плюс lastHarness. При выборе harness без поля обновлять только lastHarness. При чтении JSON принимать собственные строковые поля известных ключей, исключить повреждённые записи. Удалять очищенное значение, сохранять явный `default`. Автоматический выбор при первом открытии ничего не записывает.
- [ ] **6. Подключить формы.** Вызвать хук в `Launch` выше ключа каталога и в `Registration`. Передать его в `SessionChoices` и `Fields`. Выбирать сохранённый доступный session harness или первый установленный. Подставлять только его поля. Для `Choice` сохранять в `change`. В `Combobox` сохранить промежуточный текст локально, принимать выбор подсказки, Enter и blur, Esc отменяет. Сбрасывать локальный ввод при смене профиля или harness. Вызовы с `thread` продолжают работать через собственное состояние.
- [ ] **7. Проверить доступность.** Использовать текущие `harnessList` и `harnessInspect`. В обеих формах проверять актуальность каталога, модели, режима и профиля. Для недоступной сохранённой политики оставить выбор пустым и блокировать submit до явного выбора. При отсутствии сохранённой политики сохранить исходный `ask`. Оставить ручной ввод вне подсказок. Покрыть `"missing harness clears inherited policy"`, `"corrupt settings use first-use defaults"` и `"editing existing threads is isolated"` проверками `expect(button(/^Harness:/).textContent).toContain("Local")` и `expect(saved.get("newThreadSettings/v1")).toBe(before)` для пассивного открытия и редактирования треда.
- [ ] **8. GREEN.** Повторить шаги 2 и 4 с новой сборкой, затем `make ui-check` и `make ui-e2e`. Ожидать PASS и отсутствие изменений SDK, сгенерированных файлов и существующих сценариев редактора.
- [ ] **9. В `ui/README.md`** описать границы профиля, очистку при выходе, независимость черновика и сохранение Full access между каталогами. Сверить с браузерным сценарием шага 3.
- [ ] **10. Commit.**

```bash
git add ui/e2e/threads.spec.ts ui/README.md ui/features/threads/{new-thread-settings.ts,launch.tsx,session.tsx,create.tsx,session.test.tsx}
git diff --cached --check && git commit -F - <<'MSG'
Remember each harness selection in both web thread creation forms
MSG
```

### Task 3: T1. Профиль и файл настроек TUI

**Files:** Создать `internal/cli/tui_thread_preferences.go` и `internal/cli/tui_thread_preferences_test.go`.

**Interfaces:** Использовать `remote.Client(c config.Config) (*rpckit.HTTPClient, error)` и `api.OperatorIdentity`. Для T2 предоставить `loadThreadPreferences(ctx context.Context, c config.Config) (threadPreferences, error)` и `(prefs *threadPreferences) accept(harness, field, value string) error`. Структура содержит приватный `path string`, `LastHarness string` и `Harnesses map[string]harnessDefaults`. В `harnessDefaults` только строки `Model`, `Effort`, `PermissionMode`. JSON-ключи `lastHarness`, `harnesses`, `model`, `effort`, `permission_mode`.

- [ ] **1. Зафиксировать поведение.** По образцу `TestTUIHarnessPicker` из `tui_validation_test.go` создать `httptest.NewServer` с `rpckit.Registry`, локальным `cfg` и `TARIBOY_RPC_URL`. В каждом тесте задать `HOME` и `XDG_CONFIG_HOME` через `t.Setenv` и `t.TempDir()`. Вернуть из `daemon.identity` установку one и пользователя alice. Сохранить codex/high, claude/default, затем codex/custom-v2. Проверить чтение в новом экземпляре.

```go
// TestThreadPreferencesRestart
got, err := loadThreadPreferences(t.Context(), cfg)
if err != nil || got.LastHarness != "codex" || got.Harnesses["codex"].Effort != "high" ||
    got.Harnesses["codex"].Model != "custom-v2" || got.Harnesses["claude"].PermissionMode != "default" { t.Fatal(got, err) }
info, err := os.Stat(got.path)
if err != nil || info.Mode().Perm() != 0600 { t.Fatal("private file required") }
// TestThreadPreferencesIsolation — сменить по одному компоненту ключа
if other.path == got.path || other.LastHarness != "" { t.Fatal("shared profile") }
// TestThreadPreferencesFailure — подменить каталог обычным файлом
if err := got.accept("codex", "effort", "low"); err == nil || got.Harnesses["codex"].Effort != "low" { t.Fatal("lost in-memory edit") }
```

- [ ] **2. RED.** `go test ./internal/cli -run '^TestThreadPreferences' -count=1`. Подтвердить отсутствие загрузчика. После добавления сигнатур убедиться, что пустая реализация проваливает проверку перезапуска.
- [ ] **3. Реализовать чтение.** Вызвать `daemon.identity` через `cl.Call` с пустым объектом и закрыть idle connections. Для ключа взять JSON-массив из нормализованного контекста, цели (`c.BaseDir` для Unix, `cl.URL` для HTTP), InstallationID и PrincipalID. Имя файла — SHA-256 в hex с расширением `.json` под `os.UserConfigDir()/tariboy-next/tui/`. Если любой из двух ID пуст после TrimSpace, не читать файл и оставить путь пустым. Отсутствие файла означает первый запуск. Повреждённую запись игнорировать, возвращая пригодную для редактирования структуру. Не читать симлинки или доступный другим пользователям файл.
- [ ] **4. Реализовать запись.** `accept` меняет только переданное поле и LastHarness. Для `field == "harness"` обновлять только LastHarness. Пропускать остальные ключи, очищенные строки исключать через `omitempty`. Сначала обновить память, затем синхронно записать в `os.CreateTemp` в каталоге 0700, проверить запись и закрытие, заменить через `os.Rename` и удалить остатки при ошибке. Проверить `TestThreadPreferencesMalformed` и `TestThreadPreferencesUnverified` с `if prefs.LastHarness != "" { t.Fatal("unsafe restore") }`, для пустого ID также `if prefs.path != "" { t.Fatal("unverified disk access") }`.
- [ ] **5. GREEN.** Повторить шаг 2. Проверить отсутствие в JSON адреса, токена, пути проекта, title, prompt, execution_mode и harness_options через `TestThreadPreferencesFields` с `if strings.Contains(string(data), forbidden) { t.Fatal(forbidden) }` для каждого контрольного значения.
- [ ] **6. Commit.**

```bash
git add internal/cli/tui_thread_preferences{,_test}.go
git diff --cached --check && git commit -F - <<'MSG'
Store terminal thread choices per verified CLI profile
MSG
```

### Task 4: T2. Применение выбора в форме TUI

**Files:** Изменить `internal/cli/tui.go`, `internal/cli/tui_{forms,choices,thread_preferences,watch}.go`, `internal/cli/tui_{thread_preferences,choices}_test.go` и `docs/docs/binaries/operator-cli.mdx`.

**Interfaces:** Использовать T1, `navModel(t *testing.T) *workspace`, `selectSetting(t *testing.T, m *workspace, key string)` и `pressKey(m *workspace, code rune, mods ...tea.KeyMod) tea.Cmd`. Добавить в `tui_thread_preferences.go` методы `(m *workspace) restoreThreadChoices(p *page, defaults map[string]string) tea.Cmd` и `(f *commandForm) rememberThreadChoice(key, value string)`. Добавить `(m *workspace) checkThreadChoices(p *page) tea.Cmd` для асинхронной проверки изменённого набора. Привязать состояние только к форме `thread create`.

- [ ] **1. Написать регрессии.** Через фикстуру T1 вернуть установленные codex и claude в `core.harness.list` и политики ask/full-access для session через `core.harness.inspect`. Открыть F3, выбрать codex и Full access через меню, принять custom-v2 и high клавишей Enter. Закрыть через Discard changes. На новом workspace для той же цели повторить через `/new` и меню. Для проверки асинхронного цикла отправлять клавиши через `m.Update(tea.KeyPressMsg{Code: tea.KeyF3})` и возвращать сообщения команд через `m.Update` с учётом `tea.BatchMsg`. Вызов `pressKey` обходит `workspace.Update`, использовать его только для синхронных проверок. Проверить до submit и после изменения каталога.

```go
// TestTUINewThreadRestore — p := m.top(), f := p.form
if f.changed(p) || f.groupSummary(p, "Access") != "Full access" { t.Fatal(m.View().Content) }
args := formArgs(m.commands["thread create"].Definition, f.initial, f.values)
for _, want := range []string{"--harness=codex", "--model=custom-v2", "--effort=high", "--permission-mode=full-access"} {
    if !slices.Contains(args, want) { t.Fatal(args) }
}
// TestTUINewThreadClear — отменить правку model через Esc, подтвердить пустой effort
if f.values["model"] != "custom-v2" || f.values["effort"] != "" { t.Fatal(f.values) }
// TestTUINewThreadUnsupported — после смены режима сервер предлагает только default
if f.values["permission_mode"] != "" || f.validSettings(p) { t.Fatal("policy silently replaced") }
// TestTUINewThreadLateReply — задержать ответ alice до открытия другой формы в профиле bob
if m.top() != next || next.form.values["permission_mode"] == "full-access" { t.Fatal("stale policy") }
// TestTUINewThreadMissingHarness — codex больше не установлен
if f.values["harness"] == "codex" || f.values["model"] != "" || f.values["permission_mode"] != "" { t.Fatal(f.values) }
```

- [ ] **2. RED.** `go test ./internal/cli -run 'TestTUINewThread|TestTUIBoundThreadSettings' -count=1`. На исходной ветке повторное открытие теряет codex и high.
- [ ] **3. Загрузить профиль.** В `workspace.form` возвращать для thread create `tea.Batch` из фокуса и `restoreThreadChoices`. Делать сетевые чтения в команде с ограниченным временем, принимать через `apply` на UI-потоке. Привязать результат к странице, запросу и профилю. До окончания загрузки применять правки в памяти. Слить их по полям только с данными того же подтверждённого профиля. При закрытии формы оставить принятые правки за текущим профилем без изменения других экранов. Поздний ответ не меняет другой экран или начатую правку. При разрыве в `receiveLists` инвалидировать старую проверку и перепроверять профиль при восстановлении связи.
- [ ] **4. Подставить разрешённые значения.** Проверять режим через `harnessCatalog` и `mode()`. Запрашивать `core.harness.list` для session и `core.harness.inspect` для процессных режимов по образцу `harnessAvailability`. Для восстановления прав проверять `core.harness.inspect` с актуальными name, mode, cwd и model. Без доступного сохранённого harness оставить штатный выбор. Подставлять только отсутствующие в defaults ключи для совпадающего harness. Обновить `f.opened` только для восстановленных полей, оставить `f.initial` пустым, синхронизировать редактор через `f.load(p)` только вне активной правки. В `TestTUIBoundThreadSettings` передать пустую модель поверх сохранённой и проверить `if m.top().form.values["model"] != "" { t.Fatal("prefill overwritten") }`.
- [ ] **5. Подключить запись.** В `commandForm.save` после принятия изменения вызвать `rememberThreadChoice`. Учесть выбор через `chooseValue`, в том числе из F7 при редактировании. При смене harness заменить все три поля его набором до `validSettings`. Не писать при `load`, Esc внутри редактора и просмотре меню. Показать ошибку записи без значений полей. В `TestTUINewThreadSwitch` проверить codex → claude → codex и отказ создания через `m.finish`, затем `if f.values["effort"] != "high" { t.Fatal(f.values) }` после открытия.
- [ ] **6. Проверить права.** В `workspace.Update` после `m.update(msg)` добавить к `tea.Batch` результат `checkThreadChoices` для активной формы создания. Запускать чтение только при изменении профиля, harness, модели, каталога или режима. Игнорировать ответ для предыдущего набора. Для явного выбора из списка прав учитывать последнюю проверку этого набора. Пока идёт проверка восстановленных прав, не отправлять запрос. При неподдерживаемой политике очистить отображаемый выбор, в `validSettings` потребовать явную замену даже при доступном ask. Различать пустое значение и выбранный `default`. В `TestTUINewThreadIsolation` сравнить файл до и после thread update, fork и agent create через `if !bytes.Equal(before, after) { t.Fatal("unrelated write") }`. Убедиться, что обычный CLI обходит эту логику.
- [ ] **7. GREEN.** Повторить шаг 2, затем `go test -race ./internal/cli/...`. Ожидать PASS, включая старые проверки выбора и отмены. В `docs/docs/binaries/operator-cli.mdx` описать срок действия выбора, место файла, перенос Full access между каталогами и способ явно изменить права. Проверить F3 в изолированном терминале по сценарию ниже.
- [ ] **8. Commit.**

```bash
git add internal/cli/tui.go internal/cli/tui_{forms,choices,thread_preferences,watch}.go internal/cli/tui_{thread_preferences,choices}_test.go docs/docs/binaries/operator-cli.mdx
git diff --cached --check && git commit -F - <<'MSG'
Restore validated New thread choices in the terminal workspace
MSG
```

## Integration

- [ ] **3.1.** В изолированной среде выполнить `make build-core ui-build`. Из `ui/` запустить `node e2e/serve.mjs` и взять выведенный origin. Из `next/` запустить приватный `bin/tariboyd` по образцу `ui/e2e/daemons.ts` с `--access-mode local --listen 127.0.0.1:PORT --allowed-origins ORIGIN`. Подставить свободный порт кроме 9990. В PATH демона первым поставить временный каталог с симлинком `opencode` на `core/internal/testdata/opencode` и задать `TARIBOY_SHELL_ENV=1`. Добавить этот сервер в чистый браузерный профиль. В том же тестовом окружении открыть `bin/tariboy tui`. В Web UI указать существующий абсолютный каталог на тестовом сервере. Выбрать OpenCode и явный Default в обоих клиентах, задать разные модели `web-model` и `tui-model`. Закрыть без создания, перезапустить оба клиента и проверить, что у каждого своя модель и `bin/tariboy --json thread list` пуст. Завершить только созданные процессы.
- [ ] **3.2.** Выполнить `make check`, `git diff --check` и просмотреть `git diff --stat origin/main...HEAD`. Ожидать нулевые коды проверок и отсутствие изменений контрактов, daemon, сгенерированных файлов и старой реализации. Сопоставить результаты с [11 задачами](tasks.md).
