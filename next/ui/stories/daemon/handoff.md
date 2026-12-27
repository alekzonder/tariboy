Implemented in #592

# Handoff: Daemon settings

27.12.2026 · Web UI · Storybook → Mockup / Daemon settings · префикс `mockup-daemon-settings--`

## What changed

В [Threads](http://127.0.0.1:6006/?path=/story/patterns-threads--settings-entry) кнопка Settings внизу боковой панели открывает [Interface](http://127.0.0.1:6006/?path=/story/patterns-threads--interface). Здесь меняют видимость панелей и создают воркспейсы. Ширину меняют прямо в Threads перетаскиванием границы или клавишами ← и →. Шестерёнка рядом с названием воркспейса открывает [его страницу](http://127.0.0.1:6006/?path=/story/patterns-threads--workspace).

Сверху в левой панели расположен выбор Interface, воркспейса или сервера с поиском по имени. Со страницы воркспейса можно открыть [подключение сервера](http://127.0.0.1:6006/?path=/story/patterns-threads--server). Edit membership меняет состав воркспейса. Back to threads возвращает в исходный тред с черновиком даже после перехода в другой воркспейс. Если сервер исключили, открывается список тредов.

На [странице сервера](http://127.0.0.1:6006/?path=/story/mockup-daemon-settings--general) одна панель навигации. Пункты Configuration прокручивают общую форму к разделу. При ручной прокрутке выделяется текущий раздел. В Management отдельные страницы Connection, Daemon с Reload config и Restart, Operations и Logs. Выбор другого сервера сохраняет страницу управления. Operation retention задаёт сроки хранения истории, а Operations показывает сами операции.

Новые группы параметров сервера добавляются в `sections`. Это одновременно добавляет пункт навигации, поля формы и результаты поиска. Самостоятельному экрану управления нужен маршрут и пункт в `management`. Общие параметры AI proxy уже находятся в форме сервера.

Запуск Storybook из `next/` командой `make ui-storybook`. Макет хранит изменения в памяти до перезагрузки. Storybook и приложение используют общие компоненты из `ui/workbench/daemon`. В Storybook подключены локальные примеры.

| Story | Конфигурация и сценарий |
| --- | --- |
| `search` | Запрос `timeout` по двум разделам текущего сервера |
| `all-settings` | Запрос `budget` по всем серверам. Studio B входит в два воркспейса и показан один раз |
| `no-matches` | Пустая выдача с подсказкой о расширении поиска |
| `management` | Состояние процесса, Reload config и Restart |
| `general` | 5 полей. Тайм-аут тредов, каталоги, исполняемые файлы |
| `secure-access` | 5 полей. Режим, адреса, разрешённые источники, путь к токену в режиме legacy |
| `certificates` | 9 полей `auth` для secure. Сессии, доверенные CA, сертификаты и сроки |
| `ai-proxy` | 8 полей `proxy`. Адреса, тарифы, лимиты и хранение содержимого запросов |
| `mail` | 11 полей `mail`. Очередь, размеры, страницы, повторы |
| `review-changes`, `reload-config` | 4 поля `logging`. Уровень записи и ротация |
| `operation-retention` | 4 поля `operations.retention`. Сроки и лимиты хранения |
| `logs`, `restart`, `disconnected` | Журнал демона, перезапуск, потеря связи |

46 действующих ключей сведены в [config.ts](../../workbench/daemon/config.ts) по [конфигурации Go](../../../internal/config/), [параметрам auth](../../../libs/authkit/types.go) и [политике mail](../../../libs/mailkit/policy.go). В YAML для legacy ключ `mode` отсутствует. `--config`, `--auth-recovery`, контекст CLI и вычисляемый путь сокета не являются ключами YAML.

## Проверка

Ctrl+K или ⌘K переводит фокус в Search settings. Поиск учитывает название, подсказку и YAML-ключ. Значения полей исключены. Измените параметр прямо в выдаче и перейдите к нему стрелкой. Escape в строке поиска возвращает к прежней позиции.

Проверьте отдельные черновики Studio A и Studio B. Сервер Studio B доступен также из Release. Введите `-1m` в Thread idle timeout, проверьте ошибку и отмените изменение. В Logs найдите `unmatched` и сбросьте фильтр.

Рабочие методы и ограничения описаны в [Core API](../../../docs/docs/architecture/index.mdx#daemon-configuration) и [настройках оператора](../../README.md#daemon-settings).
