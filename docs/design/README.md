# Редизайн Mafia Host

Композиция: `igra.png` и `razdacha_roley.png` в корне. Все роли используют
`kartochki.png`; копия исходного листа включена в `web/ui/assets/roles.png`.
Каждая карта отображается отдельной областью листа без изменения оригинала.

Пробный вариант `card-pilot.png` создан встроенным imagegen. Он чище на большой
площади, но меняет контуры персонажей и не даёт убедительного преимущества
перед согласованной цельной колодой. Для выпуска выбран оригинал, как разрешил
пользователь. Пробный вариант не используется в интерфейсе.

Промпт пробы: two equal portrait 5:7 cards, Mafia with fedora/red tie/pocket
square and Doctor with glasses/green stethoscope/cross; preserve reference
black-and-white faceless silhouettes, crisp contours, black background,
no text or ornamental frames, leave bottom 15% empty for HTML title.

Палитра: #09090B, #17171B, #F2EEE6, #C5A365. Локальные PT Serif и PT Sans
из google/fonts; лицензии OFL находятся рядом с файлами шрифтов.

Этапы: ресурсы; серверная проекция и управление; игровая оболочка и раздача;
настройки/диагностика; браузерная приёмка. Каждый этап коммитится отдельно.
Звук BUG-002/003/004 остаётся отдельной работой.
