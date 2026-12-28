# DocMind

Задайте вопрос по PDF, DOCX, Markdown или TXT и откройте фрагмент, на котором основан ответ. В сканах PDF DocMind распознаёт русский и английский текст (OCR).

[**Открыть демо**](https://eclipse-vlr.github.io/docmind/) · [Видео на 30 секунд](assets/docmind-demo.mp4) · [Мобильный интерфейс](assets/docmind-mobile.png) · [OpenAPI](api/openapi.yaml) · [Скачать релиз](https://github.com/eclipse-vlr/docmind/releases/latest)

[![CI](https://github.com/eclipse-vlr/docmind/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/eclipse-vlr/docmind/actions/workflows/ci.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/eclipse-vlr/docmind)](go.mod)
[![Релиз](https://img.shields.io/github/v/release/eclipse-vlr/docmind)](https://github.com/eclipse-vlr/docmind/releases/latest)

В демо нажмите «Найти ответ», затем «Открыть в документе». В расписании увидите, что регистрация начинается в 09:30.

![Время регистрации и ссылка на источник в DocMind](assets/docmind-demo.png)

Демо ищет по словам в двух вымышленных документах. Вопросы остаются во вкладке. Ответ Qwen3 в видео записан заранее. Чтобы загрузить свои файлы и сохранять историю, запустите DocMind локально.

## Первый запуск

Нужны Git и Docker Compose с Linux-контейнерами. В Linux и macOS замените `Copy-Item` на `cp`.

```powershell
git clone https://github.com/eclipse-vlr/docmind.git
cd docmind
Copy-Item .env.example .env
docker compose --env-file .env -f deploy/docker-compose.yml up -d --build
```

Откройте [localhost:8080](http://localhost:8080). Загрузите [расписание](examples/demo/schedule.md) и [памятку](examples/demo/visitor-guide.md). Когда оба файла получат статус «Готов», выберите их и спросите «Где находится вход в здание?». В памятке найдётся ответ про северные двери.

По умолчанию включён тестовый режим `fake`. Он работает без ключей и расходов. Для генерации ответов подключите локальную Qwen3 или платный API Яндекса. При работе с Яндексом сервис отправляет ему вопросы и текст документов.

Чтобы остановить сервисы и сохранить данные, выполните `docker compose --env-file .env -f deploy/docker-compose.yml down`.

## Как обновить DocMind

1. Сохраните прежний `.env` и имя проекта Compose. До обновления остановите API и worker командой `docker compose --env-file .env -f deploy/docker-compose.yml stop api worker`.
2. Пока они остановлены, сделайте дамп PostgreSQL через [`pg_dump`](https://www.postgresql.org/docs/17/app-pgdump.html) и копию файлов из тома `document_files`. Храните их отдельно от томов проекта.
3. Обновите код и запустите `docker compose --env-file .env -f deploy/docker-compose.yml up -d --build`. Миграции выполняются автоматически перед запуском API и worker.

## Как работает DocMind

API на Go сохраняет файл и ставит задание в очередь PostgreSQL. Фоновый worker извлекает текст и строит индекс. Когда вы задаёте вопрос, API ищет фрагменты через pgvector только в выбранных документах вашей библиотеки. Он проверяет ссылки модели перед отправкой ответа. Проверьте по цитатам, верно ли модель истолковала текст.

- **[Нагрузка](testdata/README.md#нагрузочный-тест).** 4 000 запросов без ошибок. При 8 клиентах и 1 000 файлах p95 составил 34,32 мс. Каждый запрос выбирал один TXT. Измеряли HTTP, поиск в PostgreSQL и запись истории. Вместо модели использовали режим `fake`.
- **[Поиск](testdata/README.md#поиск-по-документации-go).** На 20 фрагментах документации Go векторный и гибридный поиск нашли нужный источник в первой пятёрке для 8 из 8 вопросов. В 6 случаях он был первым. Векторный поиск остаётся основным.

<details>
<summary>Схема, инженерные решения и тесты</summary>

```mermaid
flowchart TB
  UI[Браузер] --> API[Go API]
  API -->|Оригиналы| Files[(Файлы)]
  API -->|Метаданные и задания| DB[(PostgreSQL + pgvector)]
  DB -->|Задание| W[Worker]
  Files -->|Чтение| W
  W -->|Текст и векторы| DB
  API -->|Вопрос и ID файлов| R[Поиск в Go API]
  R <-->|Фрагменты| DB
  R --> M[Модель ответа]
  M --> V[Проверка ссылок в Go API]
  V -->|Ответ и цитаты| UI
```

| Сценарий | Решение | Как проверяем |
|---|---|---|
| Два одинаковых файла загружаются одновременно | [Уникальный хеш в рамках библиотеки](internal/storage/postgres/upload.go) | [Одна задача на обработку](tests/integration/upload_hash_test.go) |
| Worker завис, задание получил другой процесс | [Срок аренды, номер попытки и поколение задания](internal/storage/postgres/ingestion.go) | [Запоздалая запись отклоняется](tests/integration/ingestion_test.go) |
| Файл удалён во время поиска | [Повторная проверка доступа в транзакции](internal/storage/postgres/search.go) | [Удаление между проверкой и запросом](tests/integration/search_test.go) |
| Модель сослалась на неизвестный фрагмент | [Проверка идентификаторов](internal/llm/chat.go) | [Ответ с выдуманной ссылкой отклоняется](tests/integration/questions_test.go) |
| Несколько запросов делят дневной бюджет | [Резерв до вызова провайдера](internal/storage/postgres/usage.go) | [Конкурентные запросы и расчёт расходов](tests/integration/usage_test.go) |

**Почему очередь в PostgreSQL.** Метаданные документа и задание фиксируются одной транзакцией. Worker выбирает свободную запись через `SKIP LOCKED` и освобождает блокировку до обработки файла. При сбое задание можно получить повторно. [Контрольные точки](tests/integration/checkpoints_test.go) позволяют использовать уже рассчитанные векторы.

</details>

## Настройки и проверки

<details>
<summary>Доступ к библиотекам и ключи</summary>

Для локальной работы вход по умолчанию отключён. Перед включением авторизации остановите API и worker. После первого включения база требует настройки входа при каждом запуске API. Не подключайте к ней старую версию приложения.

Задайте `DOCMIND_ACCOUNTS` в `.env` в формате `owner:<хеш>,anna:<хеш>` и пересоздайте API. Для `scripts/local.ps1` задайте переменную в окружении PowerShell. Для каждого пользователя отдельно выполните обе команды в PowerShell 7.4+.

```powershell
$key = [Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(32))
[Convert]::ToHexString([Security.Cryptography.SHA256]::HashData([Text.Encoding]::ASCII.GetBytes($key))).ToLowerInvariant()
```

Команда выводит хеш. Сохраните сам ключ из `$key` в менеджере паролей. Для входа введите имя и ключ. Вне localhost используйте HTTPS для HTTP Basic. На общем компьютере открывайте приватное окно, поскольку браузер запоминает вход.

После обновления с v1.1.0 прежняя библиотека, история и расходы принадлежат `owner`. Только он видит общие метрики и управляет доступом в разделе «Пользователи». Ключ виден один раз. Отзыв доступа блокирует новые запросы и сохраняет библиотеку. Возвращайте доступ только прежнему владельцу. Для смены ключа у аккаунта из `.env` замените хеш. Не дублируйте в конфигурации имена из интерфейса.

Дневной лимит общий. Интерфейс показывает расходы и резерв текущей библиотеки. Другие пользователи могут исчерпать общий лимит раньше.

Команды `go run ./cmd/reindex -account anna -document <UUID>` и `go run ./cmd/search -account anna` требуют доступа к БД. Без `-account` они работают с библиотекой `owner`.

</details>

<details>
<summary>Форматы, OCR и ограничения</summary>

Файл может занимать до 10 МиБ. Вопрос ограничен 4 000 байтами и 20 документами. Спецификация API доступна по адресу `/openapi.yaml`.

- **DOCX.** DocMind читает основной текст и таблицы. Ссылка ведёт к фрагменту, поскольку нумерация страниц зависит от вёрстки. Изображения внутри DOCX не распознаются.
- **PDF.** Tesseract обрабатывает до 20 страниц без текста на файл, включая пустые. Если на странице есть хотя бы частичный текстовый слой, OCR пропускает её. Сверяйте даты и числа с оригиналом. Вне Docker для worker нужны Poppler, prlimit и Tesseract со словарями `rus` и `eng`.

</details>

<details>
<summary>Модели, гибридный поиск и лимит расходов</summary>

В режиме `fake` DocMind возвращает целый фрагмент по совпадению слов. Для локальной генерации используйте Ollama. Для платных запросов к Alice AI задайте в `.env` переменные `CHAT_PROVIDER=yandex`, `EMBEDDING_PROVIDER=yandex`, `YANDEX_API_KEY` и `YANDEX_FOLDER_ID`. По умолчанию лимит составляет 100 ₽ за сутки UTC. Приложение оценивает расходы по токенам. Сумма в счёте может отличаться.

Чтобы добавить поиск по словам к векторному, задайте `SEARCH_MODE=hybrid` в `.env` и пересоздайте API. Для CLI и `scripts/local.ps1` задайте переменную в окружении. Режим объединяет позиции методом RRF без переиндексации и дополнительных вызовов модели. Поле `distance` по-прежнему показывает косинусное расстояние. При смене модели векторизации переиндексируйте документы.

</details>

<details>
<summary>Локальная Qwen3 через Ollama</summary>

В PowerShell 7 выполните `pwsh -NoProfile -File scripts/local.ps1`. Нужен Docker с Linux-контейнерами и поддержкой `!override` в Compose. Первый запуск загружает образы и около 2 ГБ весов в том `docmind_ollama_models`. Стенд `docmind-local` использует `.env.example`, отдельную БД и файлы. После загрузки модели работают во внутренней сети. Порты Ollama и БД закрыты снаружи.

Откройте [127.0.0.1:18082](http://127.0.0.1:18082) и загрузите [расписание](examples/demo/schedule.md). Спросите о времени регистрации, затем о цене парковки. Ожидаются 09:30 и отказ без ссылок. Если задана `DOCMIND_ACCOUNTS`, скрипт проверит запрос входа. После входа проверьте готовность БД на `/readyz`.

Остановите стенд без потери данных командой `pwsh -NoProfile -File scripts/local.ps1 -Stop`. Без PowerShell выполните `docker volume create docmind_ollama_models`, затем `docker compose -p docmind-local --env-file .env.example -f deploy/docker-compose.yml -f deploy/compose.local.yml up -d --build`. Для остановки замените `up -d --build` на `down`.

[Qwen3 Embedding 0.6B](https://ollama.com/library/qwen3-embedding:0.6b) строит векторы из 256 чисел. [Qwen3 1.7B](https://ollama.com/library/qwen3:1.7b) отвечает на вопросы. Чтобы заменить их, задайте `OLLAMA_EMBEDDING_MODEL` с поддержкой [нужной размерности](https://docs.ollama.com/api/embed) или `OLLAMA_CHAT_MODEL` с поддержкой [JSON Schema](https://docs.ollama.com/api/chat). При замене весов энкодера под прежним именем измените `EMBEDDING_SPACE_EPOCH` и переиндексируйте документы.

Без Compose загрузите модели заранее, отключите облачные функции Ollama и задайте `CHAT_PROVIDER=local` и `EMBEDDING_PROVIDER=local`. Адрес по умолчанию — `OLLAMA_URL=http://127.0.0.1:11434`. Для медленного CPU возьмите тайм-ауты из [конфигурации стенда](deploy/compose.local.yml).

</details>

<details>
<summary>Резервные копии и восстановление</summary>

Для Compose с PostgreSQL 17 и миграцией 015 нужен PowerShell 7.4+. Создайте закрытый каталог на зашифрованном диске вне репозитория. Первая команда создаёт копию, вторая назначает ежедневный запуск в Windows.

```powershell
./scripts/backup.ps1 -Destination D:\DocMindBackup
./scripts/schedule-backup.ps1 -Destination D:\DocMindBackup -At 03:30
```

Если имя проекта отличается от `docmind`, укажите `-Project` в обеих командах. Для задания нужны активный сеанс пользователя, Docker и работающий PostgreSQL. Проверьте расписание с `-WhatIf` перед регистрацией.

На время копирования скрипт останавливает API и worker, затем запускает только ранее работавшие сервисы. Не запускайте миграции и другие операции записи в это время. Копии содержат БД, файлы и контрольные суммы. Скрипт не шифрует и не удаляет копии. Храните `.env` отдельно. Каталоги `.partial` непригодны для восстановления.

Команда `./scripts/backup.ps1 -From '<каталог-копии>' -RestoreToNewProject dmrestoretest01` проверяет доверенную копию без сети в двух новых томах. Рабочая установка остаётся без изменений. Перед запуском совместимой версии API задайте новый пароль роли `docmind` через локальный сокет PostgreSQL и проверьте ключи, отозванные после создания копии.

</details>

<details>
<summary>Демо в Docker и сборка для GitHub Pages</summary>

Для [демо в Docker](http://127.0.0.1:18083) выполните `docker compose --env-file .env.example -f deploy/compose.demo.yml up -d --build`. Для остановки замените `up -d --build` на `stop`. Порт по умолчанию доступен только на localhost.

Демо работает без БД, ключей и платных вызовов. Загрузка, удаление и история отключены. Лимит — 30 вопросов за скользящую минуту на процесс в Docker или вкладку в браузере. В сборке из этого репозитория кнопка «Примеры ответов Qwen3» показывает три записи локальных тестов.

Для GitHub Pages нужны Go из `go.mod` и Node.js 18+. Выполните `node scripts/build-pages.mjs`, затем `node tests/frontend/pages.mjs`. Публикуйте только содержимое нового каталога `bin/pages`. Для повторной сборки передайте обеим командам один и тот же новый путь.

</details>

<details>
<summary>Метрики и тесты</summary>

Владелец видит в `/metrics` очередь, активные задачи и ошибки
(`docmind_ai_ingestion_queued`, `_processing`, `_failed`).
Суточные расходы, резерв и лимит — `docmind_ai_day_{estimated,reserved,limit}_nanorub`.
Делите значения на миллиард для перевода в рубли. При
`docmind_ai_day_initialized 0` дневная запись ещё не создана.

API обрабатывает два вопроса одновременно. Ещё шесть могут ждать до 500 мс.
Если очередь заполнена или ожидание истекло, API возвращает HTTP 503.

Для тестов нужны Node.js 18+, Docker и PowerShell 7.

```powershell
node --test tests/frontend/workspace.test.js tests/frontend/usage.test.js
docker build --target test .
pwsh -NoProfile -File scripts/evaluate.ps1
```

Для оценки на локальной Qwen3 добавьте `-LocalModel`. Модели должны быть [загружены заранее](testdata/README.md). Платные API не используются.

[Как измерить нагрузку](testdata/README.md#нагрузочный-тест) · [Результаты Qwen3 и Яндекса](testdata/README.md#сравнение-моделей)

</details>
