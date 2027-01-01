# Tasks · 0.3.0 · Queue Ledger

Выбран вариант A. Добавлены формы, статусы и зависимости, обсуждения, права, владельцы, перенос, Goal, работа без связи и восстановление после конфликта. Зафиксированы [решение](APPROVALS.md), [аудит](DESIGN-REVIEW.md) и [повторная проверка](VISUAL-QA.md). В 0.3.0 управление целью перенесено в настройки агента. Importance сортируется по возрастанию. Компоненты из modules/tasks/ui/src используются в расширении и Storybook.

Запустите из next команду `npm run storybook -w ./ui`. Для статической сборки адреса те же при порте 6006. Каждый пример запускается со свежими демоданными. В полноэкранном режиме ширина зависит от окна.

| Раздел | Storybook | Без панелей |
| --- | --- | --- |
| 00 Overview | [Design Brief](http://127.0.0.1:6006/?path=/story/tasks-00-overview--design-brief) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-00-overview--design-brief&viewMode=story) |
| 02 Foundations | [Ledger](http://127.0.0.1:6006/?path=/story/tasks-02-foundations--ledger) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-02-foundations--ledger&viewMode=story) |
| 03 Components | [Task Controls](http://127.0.0.1:6006/?path=/story/tasks-03-components--task-controls) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-03-components--task-controls&viewMode=story) |
| 03 Components | [Comment](http://127.0.0.1:6006/?path=/story/tasks-03-components--comment) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-03-components--comment&viewMode=story) |
| 04 Patterns | [Filters](http://127.0.0.1:6006/?path=/story/tasks-04-patterns--filters) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-04-patterns--filters&viewMode=story) |
| 04 Patterns | [Pagination](http://127.0.0.1:6006/?path=/story/tasks-04-patterns--pagination) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-04-patterns--pagination&viewMode=story) |
| 04 Patterns | [First Queue](http://127.0.0.1:6006/?path=/story/tasks-04-patterns--first-queue) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-04-patterns--first-queue&viewMode=story) |
| 04 Patterns | [Empty Queue](http://127.0.0.1:6006/?path=/story/tasks-04-patterns--empty-queue) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-04-patterns--empty-queue&viewMode=story) |
| 04 Patterns | [No Matches](http://127.0.0.1:6006/?path=/story/tasks-04-patterns--no-matches) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-04-patterns--no-matches&viewMode=story) |
| 04 Patterns | [Loading](http://127.0.0.1:6006/?path=/story/tasks-04-patterns--loading) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-04-patterns--loading&viewMode=story) |
| 04 Patterns | [Saving](http://127.0.0.1:6006/?path=/story/tasks-04-patterns--saving) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-04-patterns--saving&viewMode=story) |
| 05 Layouts | [Server Selection](http://127.0.0.1:6006/?path=/story/tasks-05-layouts--server-selection) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-05-layouts--server-selection&viewMode=story) |
| 06 Pages | [Queue](http://127.0.0.1:6006/?path=/story/tasks-06-pages--queue) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-06-pages--queue&viewMode=story) |
| 06 Pages | [Task Details](http://127.0.0.1:6006/?path=/story/tasks-06-pages--task-details) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-06-pages--task-details&viewMode=story) |
| 06 Pages | [New Task](http://127.0.0.1:6006/?path=/story/tasks-06-pages--new-task) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-06-pages--new-task&viewMode=story) |
| 06 Pages | [Edit Task](http://127.0.0.1:6006/?path=/story/tasks-06-pages--edit-task) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-06-pages--edit-task&viewMode=story) |
| 06 Pages | [New Subtask](http://127.0.0.1:6006/?path=/story/tasks-06-pages--new-subtask) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-06-pages--new-subtask&viewMode=story) |
| 06 Pages | [Discussion](http://127.0.0.1:6006/?path=/story/tasks-06-pages--discussion) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-06-pages--discussion&viewMode=story) |
| 06 Pages | [Manage Queues](http://127.0.0.1:6006/?path=/story/tasks-06-pages--manage-queues) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-06-pages--manage-queues&viewMode=story) |
| 06 Pages | [Branch Access](http://127.0.0.1:6006/?path=/story/tasks-06-pages--branch-access) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-06-pages--branch-access&viewMode=story) |
| 06 Pages | [Move Branch](http://127.0.0.1:6006/?path=/story/tasks-06-pages--move-branch) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-06-pages--move-branch&viewMode=story) |
| 06 Pages | [Agent Goal](http://127.0.0.1:6006/?path=/story/tasks-06-pages--agent-goal) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-06-pages--agent-goal&viewMode=story) |
| 07 User flows | [Assign Work](http://127.0.0.1:6006/?path=/story/tasks-07-user-flows--assign-work) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-07-user-flows--assign-work&viewMode=story) |
| 07 User flows | [Invite Agent](http://127.0.0.1:6006/?path=/story/tasks-07-user-flows--invite-agent) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-07-user-flows--invite-agent&viewMode=story) |
| 07 User flows | [Review Completed Subtasks](http://127.0.0.1:6006/?path=/story/tasks-07-user-flows--review-completed-subtasks) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-07-user-flows--review-completed-subtasks&viewMode=story) |
| 07 User flows | [Reopen Ancestors](http://127.0.0.1:6006/?path=/story/tasks-07-user-flows--reopen-ancestors) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-07-user-flows--reopen-ancestors&viewMode=story) |
| 07 User flows | [Resume Delivery](http://127.0.0.1:6006/?path=/story/tasks-07-user-flows--resume-delivery) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-07-user-flows--resume-delivery&viewMode=story) |
| 08 Responsive | [Desktop](http://127.0.0.1:6006/?path=/story/tasks-08-responsive--desktop) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-08-responsive--desktop&viewMode=story) |
| 08 Responsive | [Tablet](http://127.0.0.1:6006/?path=/story/tasks-08-responsive--tablet) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-08-responsive--tablet&viewMode=story) |
| 08 Responsive | [Mobile](http://127.0.0.1:6006/?path=/story/tasks-08-responsive--mobile) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-08-responsive--mobile&viewMode=story) |
| 08 Responsive | [Mobile Details](http://127.0.0.1:6006/?path=/story/tasks-08-responsive--mobile-details) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-08-responsive--mobile-details&viewMode=story) |
| 09 Edge cases | [Long Content](http://127.0.0.1:6006/?path=/story/tasks-09-edge-cases--long-content) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-09-edge-cases--long-content&viewMode=story) |
| 09 Edge cases | [Read Error](http://127.0.0.1:6006/?path=/story/tasks-09-edge-cases--read-error) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-09-edge-cases--read-error&viewMode=story) |
| 09 Edge cases | [Connection Lost](http://127.0.0.1:6006/?path=/story/tasks-09-edge-cases--connection-lost) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-09-edge-cases--connection-lost&viewMode=story) |
| 09 Edge cases | [Unconfirmed Save](http://127.0.0.1:6006/?path=/story/tasks-09-edge-cases--unconfirmed-save) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-09-edge-cases--unconfirmed-save&viewMode=story) |
| 09 Edge cases | [Edit Conflict](http://127.0.0.1:6006/?path=/story/tasks-09-edge-cases--edit-conflict) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-09-edge-cases--edit-conflict&viewMode=story) |
| 09 Edge cases | [Hidden Or Missing](http://127.0.0.1:6006/?path=/story/tasks-09-edge-cases--hidden-or-missing) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-09-edge-cases--hidden-or-missing&viewMode=story) |
| 09 Edge cases | [Missing Extension](http://127.0.0.1:6006/?path=/story/tasks-09-edge-cases--missing-extension) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-09-edge-cases--missing-extension&viewMode=story) |
| 09 Edge cases | [Incompatible Api](http://127.0.0.1:6006/?path=/story/tasks-09-edge-cases--incompatible-api) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-09-edge-cases--incompatible-api&viewMode=story) |
| 09 Edge cases | [Validation](http://127.0.0.1:6006/?path=/story/tasks-09-edge-cases--validation) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-09-edge-cases--validation&viewMode=story) |

# Tasks · 0.1.0 · 1 января 2027

Точка решения — выбор концепции. Исходники расположены в [modules/tasks/ui/stories](../../../modules/tasks/ui/stories/), состояние — в [.design-status.json](../../../.design-status.json). Испытания и флаги проверки относятся только к трём концепциям. Прежняя область Settings сохранена в [previous-settings.json](previous-settings.json).

1. [Первый вариант](screenshots/before/) использует общую очередь, фильтры, создание и назначение, с тремя разными способами навигации.
2. [Второй вариант](screenshots/after/) показывает родителя в A, все группы в B, следующую задачу в C. Убраны вложенные рамки, исправлены отступы панели, размеры кнопок, ввод заголовка и возврат фокуса.
3. [Материалы для выбора](screenshots/concepts/) уточняют подпись Parent в A, добавляют прямой переход к родителю в B и показывают ключ следующей задачи на планшете в C. Повторно проверен возврат к кнопке родителя.

## Открыть исходные концепции

В каталоге next запустить `npm run storybook -w ./ui` с установленными зависимостями. Открыть [краткое описание](http://127.0.0.1:6006/?path=/story/tasks-00-overview--design-brief). Только демонстрационные данные в памяти. Для сброса перезагрузить страницу.

| Концепция | Storybook | Без панелей | Реальные снимки |
| --- | --- | --- | --- |
| A · Queue Ledger | [Desktop](http://127.0.0.1:6006/?path=/story/tasks-01-concepts-a-queue-ledger--desktop) · [Tablet](http://127.0.0.1:6006/?path=/story/tasks-01-concepts-a-queue-ledger--tablet) · [Mobile](http://127.0.0.1:6006/?path=/story/tasks-01-concepts-a-queue-ledger--mobile) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-01-concepts-a-queue-ledger--desktop&viewMode=story) | [1440](screenshots/concepts/a1440.png) · [768](screenshots/concepts/a768.png) · [390](screenshots/concepts/a390.png) |
| B · Agent Lanes | [Desktop](http://127.0.0.1:6006/?path=/story/tasks-01-concepts-b-agent-lanes--desktop) · [Tablet](http://127.0.0.1:6006/?path=/story/tasks-01-concepts-b-agent-lanes--tablet) · [Mobile](http://127.0.0.1:6006/?path=/story/tasks-01-concepts-b-agent-lanes--mobile) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-01-concepts-b-agent-lanes--desktop&viewMode=story) | [1440](screenshots/concepts/b1440.png) · [768](screenshots/concepts/b768.png) · [390](screenshots/concepts/b390.png) |
| C · Branch Focus | [Desktop](http://127.0.0.1:6006/?path=/story/tasks-01-concepts-c-branch-focus--desktop) · [Tablet](http://127.0.0.1:6006/?path=/story/tasks-01-concepts-c-branch-focus--tablet) · [Mobile](http://127.0.0.1:6006/?path=/story/tasks-01-concepts-c-branch-focus--mobile) | [Открыть](http://127.0.0.1:6006/iframe.html?id=tasks-01-concepts-c-branch-focus--desktop&viewMode=story) | [1440](screenshots/concepts/c1440.png) · [768](screenshots/concepts/c768.png) · [390](screenshots/concepts/c390.png) |
