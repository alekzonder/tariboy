# Проверка концепций 0.1.0

## Область

Ключевой экран developer с активным тредом Preserve the timeout. Три концепции, отдельные истории Desktop, Tablet, Mobile. Storybook 11, Chromium Playwright, синтетические данные. Проверялись первый экран и документ целиком после готовности шрифтов и изображений. У приложения прокрутка внутри ленты, поэтому высота документа равна высоте окна. Поведение ленты проверялось отдельно.

| Размер | A | B | C |
| --- | --- | --- | --- |
| 1920 × 1080 | [A](screenshots/desktop/a-1920.png) | [B](screenshots/desktop/b-1920.png) | [C](screenshots/desktop/c-1920.png) |
| 1440 × 900 | [A](screenshots/desktop/a-1440.png) | [B](screenshots/desktop/b-1440.png) | [C](screenshots/desktop/c-1440.png) |
| 1280 × 800 | [A](screenshots/desktop/a-1280.png) | [B](screenshots/desktop/b-1280.png) | [C](screenshots/desktop/c-1280.png) |
| 1024 × 768 | [A](screenshots/desktop/a-1024.png) | [B](screenshots/desktop/b-1024.png) | [C](screenshots/desktop/c-1024.png) |
| 768 × 1024 | [A](screenshots/tablet/a-768.png) | [B](screenshots/tablet/b-768.png) | [C](screenshots/tablet/c-768.png) |
| 430 × 932 | [A](screenshots/mobile/a-430.png) | [B](screenshots/mobile/b-430.png) | [C](screenshots/mobile/c-430.png) |
| 390 × 844 | [A](screenshots/mobile/a-390.png) | [B](screenshots/mobile/b-390.png) | [C](screenshots/mobile/c-390.png) |
| 375 × 812 | [A](screenshots/mobile/a-375.png) | [B](screenshots/mobile/b-375.png) | [C](screenshots/mobile/c-375.png) |
| 360 × 800 | [A](screenshots/mobile/a-360.png) | [B](screenshots/mobile/b-360.png) | [C](screenshots/mobile/c-360.png) |
| 320 × 568 | [A](screenshots/mobile/a-320.png) | [B](screenshots/mobile/b-320.png) | [C](screenshots/mobile/c-320.png) |

## Прогоны

- Первый проход. Снимки исходного состояния и трёх концепций, визуальный анализ и измерения. В C текст Runs расходился с доступным именем. Закрытие истории по Escape теряло фокус. На 320 px названия обрезались, в B дублировалась навигация.
- Повтор. Перенос статуса, исправленные переключатели и возврат фокуса. Изменение кнопки темы потребовало включить в доступное имя видимый статус. Устранена обрезка пагинации внизу короткого диалога.
- Контроль. 30 комбинаций, по два снимка для каждой. Ширина документа не превышала ширину окна. В 320 × 568 [история](screenshots/mobile/a-dialog.png) показывает все шесть записей и навигацию. Уменьшение пустого ввода при высоте до 620 px вернуло 34 px для чтения. Клавиатурный фокус с контуром 2 px возвращался на вызвавшую кнопку. В мобильной основной области проверены цели 44 px.
- Проверены обе пагинации до второй страницы, переключение личного и агентского тредов, возврат к черновику, отправка уточнения, тестовое вложение, раскрытие команды, Home / End, Shift+Enter и [600 символов кириллицы](screenshots/mobile/a-long.png). На фикстурах просмотрены [лимит вложений](screenshots/mobile/a-error.png), [первое открытие](screenshots/mobile/a-empty.png), ошибка и отключение связи. Полный набор состояний выбранного варианта относится к следующему этапу.
- В финальном прогоне axe с правилами WCAG 2.0–2.2 A/AA не сообщил о нарушениях на 30 ключевых экранах. Проверены reduced motion, ширина, высота и пересечения. Результаты автоматических измерений сверяли со снимками. Элементы, уходящие за верхнюю границу прокручиваемой ленты, не перекрывают заголовок.
- Успешны make frontend-check, 461 тест, сборка Storybook, проверка 9 интерактивных ссылок на статической сборке. После сборки выполнена визуальная проверка [A](screenshots/concepts/a.png), [B](screenshots/concepts/b.png), [C](screenshots/concepts/c.png).

## Ограничения

Масштаб 200% моделировался областью 640 × 400 CSS px. Физические устройства, экранная клавиатура и скринридеры не проверялись. Полное соответствие WCAG не подтверждено. Время в C демонстрационное. Работа с файлами и отправка имитируются локально. Рабочие серверы, реальные агенты и производственное хранение черновиков не задействованы.

# B · Повторная проверка 0.2.0

Проверка в Chromium через Playwright. [Полноэкранный каталог](http://127.0.0.1:6034/iframe.html?viewMode=story&id=00-overview-inspector--review) содержит 52 проверенные ссылки на сцены и элементы системы. [Снимки 35 экранов и состояний](screenshots/inspector/after) при 1440 × 900 и 390 × 844 сделаны после загрузки шрифтов и изображений. Отдельно проверены шесть вложенных адаптивных представлений.

| Размер | Первый экран | Полная страница |
| --- | --- | --- |
| 1920 × 1080 | [Снимок](screenshots/inspector/matrix/active-1920.png) | [Вся страница](screenshots/inspector/matrix/active-1920-full.png) |
| 1440 × 900 | [Снимок](screenshots/inspector/matrix/active-1440.png) | [Вся страница](screenshots/inspector/matrix/active-1440-full.png) |
| 1280 × 800 | [Снимок](screenshots/inspector/matrix/active-1280.png) | [Вся страница](screenshots/inspector/matrix/active-1280-full.png) |
| 1024 × 768 | [Снимок](screenshots/inspector/matrix/active-1024.png) | [Вся страница](screenshots/inspector/matrix/active-1024-full.png) |
| 768 × 1024 | [Снимок](screenshots/inspector/matrix/active-768.png) | [Вся страница](screenshots/inspector/matrix/active-768-full.png) |
| 430 × 932 | [Снимок](screenshots/inspector/matrix/active-430.png) | [Вся страница](screenshots/inspector/matrix/active-430-full.png) |
| 390 × 844 | [Снимок](screenshots/inspector/matrix/active-390.png) | [Вся страница](screenshots/inspector/matrix/active-390-full.png) |
| 375 × 812 | [Снимок](screenshots/inspector/matrix/active-375.png) | [Вся страница](screenshots/inspector/matrix/active-375-full.png) |
| 360 × 800 | [Снимок](screenshots/inspector/matrix/active-360.png) | [Вся страница](screenshots/inspector/matrix/active-360-full.png) |
| 320 × 568 | [Снимок](screenshots/inspector/matrix/active-320.png) | [Вся страница](screenshots/inspector/matrix/active-320-full.png) |
| 640 × 400 | [Снимок](screenshots/inspector/matrix/active-640.png) | [Вся страница](screenshots/inspector/matrix/active-640-full.png) |

1. На этапе разработки проверены размеры, навигация, состояние переходов, длинные значения, разрешения, обе пагинации и возврат из журнала. Найдены переполнение с восемью файлами и потеря фокуса после Edit draft. На статической сборке повторены проверки, включая горячие клавиши и Scroll, Enter, Shift+Enter, Escape, Home/End и reduced motion.
2. [Измерения](screenshots/inspector/matrix/geometry.json) и [результаты по состояниям](screenshots/inspector/second/edge.txt). У Active нет горизонтального переполнения, измеренных пересечений или обрезки управляющих элементов. На 320 × 568 с 600 символами и восемью файлами Send переместился с недоступного уровня до y=466–510 px. Повтор с сохранением черновика и явным выбором назначения прошёл. В тесте редактирования фокус в textarea. В 41 сцене и матрице Active axe не выявил нарушений по выбранным правилам WCAG A/AA. На большом экране часть кнопок ниже целевой мобильной высоты 44 px.
3. Дополнительно через интерфейс создан тестовый агент timeout-reviewer в Studio A. После заполнения имени, каталога, разрешений и инструкции открылся первый тред. Проверены открытие каталога через оболочку Storybook и все ID ссылок в статической сборке.

Не проверялись аппаратные телефоны, экранная клавиатура и скринридер. Эквивалент масштаба 200% проверялся в области 640 × 400 CSS px. Автоматический аудит охватывает содержимое макета и не подтверждает полное соответствие WCAG.

## Проверка исправлений

- На 320 × 568 проверены повторная отправка через Retry upload and send и разовое разрешение с Enter, видимость Send и удаление восьмого файла. Клавиатурный фокус переходит на [седьмой файл](screenshots/inspector/keyboard/large-draft-removed.png), число вложений меняется с восьми на семь. В пяти целевых сценах axe не нашёл нарушений.
- Контроль клавиатуры выполнен на пересобранном Storybook. Escape и текстовая кнопка Close возвращают фокус в Automatic runs, следующий Tab ведёт к Agent settings. Выбор Start new thread возвращает фокус в Message, текст и файлы остаются до явной отправки. Проверка повторена независимо.
- В статической сборке кликабельные переходы указывают на существующие идентификаторы. Прямые ссылки открываются на локальном сервере. Сообщения, тестовые файлы, статусы и запуск моделируются в памяти. Рабочие API не задействованы.
- На итоговой версии прошли сборка статического Storybook и `make frontend-check` в next/ с 465 тестами в 35 файлах, проверкой типов, форматирования, ESLint, границ пакетов и сборкой Next. Промежуточные параллельные запуски выборочных тестов на загруженном хосте давали таймауты. На контрольном полном прогоне таймауты отсутствовали. Статический браузерный аудит ограничен целевыми сценами Inspector.
