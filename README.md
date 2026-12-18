# DocMind

Сервис на Go для вопросов по выбранным TXT, Markdown и PDF. Загружаете файлы,
задаёте вопрос и сверяете ответ с цитатами из документов.
Над полем вопроса видно, какая модель отвечает и за что взимается плата.

В списке файлов видны этап обработки и число проиндексированных фрагментов. После ошибки нажмите «Повторить обработку».

После проверки ответа сервер передаёт текст частями. Если связь оборвалась, проверьте историю перед повторной отправкой вопроса.

Кнопка «Открыть в документе» выделяет цитату среди фрагментов текста. Для PDF видны номера страниц. Соседние фрагменты могут частично повторяться.

Каждый вопрос с ответом и цитатами сохраняется в PostgreSQL. Диалог можно
удалить из истории. При удалении файла исчезают все диалоги, где он был выбран.

Пример в бесплатном режиме `fake`:

> **Вопрос:** Когда начинается регистрация?
>
> **Фрагмент ответа:** «Регистрация начинается в 09:30».
>
> **Источник:** [schedule.md](examples/demo/schedule.md).

<details>
<summary>Интерфейс на компьютере и телефоне</summary>

![Ответ и цитата в тёмной теме](assets/docmind-demo.png)

<img src="assets/docmind-mobile.png" width="390" alt="Мобильный интерфейс DocMind, ширина 390 пикселей">

</details>

## Первый ответ

Нужны Git и Docker с Compose в режиме Linux-контейнеров. В новом каталоге,
в PowerShell:

```powershell
git clone https://github.com/eclipse-vlr/docmind.git
cd docmind
Copy-Item .env.example .env
docker compose --env-file .env -f deploy/docker-compose.yml up -d --build
```

В Linux/macOS вместо `Copy-Item` используйте `cp`. При обновлении сохраняйте
существующий `.env`.

Для обновления существующей установки:

1. До обновления кода и образов остановите API и worker:
   `docker compose --env-file .env -f deploy/docker-compose.yml stop api worker`.
2. Пока они остановлены, сделайте резервную копию PostgreSQL через
   [`pg_dump`](https://www.postgresql.org/docs/17/app-pgdump.html) и файлов из тома
   `document_files`. Храните копии отдельно от томов проекта.
3. После успешного копирования обновите код и запустите
   `docker compose --env-file .env -f deploy/docker-compose.yml up -d --build`.
   Compose автоматически применит миграции перед запуском API и worker.

Откройте [localhost:8080](http://localhost:8080), загрузите
[расписание](examples/demo/schedule.md) и [памятку](examples/demo/visitor-guide.md).
Дождитесь статуса «Готов», выберите оба файла и задайте вопрос из примера.
Все сведения в этих документах вымышлены.

| Ещё один шаг | Результат в `fake` |
|---|---|
| «Где находится вход в здание?» | Северные двери; источник — `visitor-guide.md` |
| «Какой пароль от Wi-Fi?» | Недостаточно информации, источников нет |
| Снять выбор с расписания и спросить о регистрации | Недостаточно информации; снятый с выбора файл не цитируется |

Остановка с сохранением файлов и БД:

```powershell
docker compose --env-file .env -f deploy/docker-compose.yml down
```

## Как устроен

```mermaid
flowchart TB
  subgraph Upload[Загрузка и обработка]
    direction LR
    File[Файл] --> API[Go API]
    API --> Store[(Файлы)]
    API --> DB[(PostgreSQL / pgvector)]
    Store -->|исходник| Worker
    DB -->|задание| Worker
    Worker -->|фрагменты и векторы| DB
  end
  subgraph Ask[Вопрос и ответ]
    direction LR
    Question[Вопрос и ID файлов] --> Search[Go API: поиск в pgvector]
    Search --> Model[fake / Ollama / Яндекс]
    Model --> Check[Go API: проверка источников]
    Check --> Answer[Ответ и цитаты]
  end
  Upload --> Ask
```

## Режимы и ограничения

| Режим | Поведение |
|---|---|
| `fake`, по умолчанию | Возвращает целый фрагмент по совпадению слов; без ключей, внешних AI-запросов и оплаты |
| `local` / Ollama | Ищет фрагменты и отвечает на компьютере пользователя. Ключи не нужны |
| `yandex` / Alice AI | Формирует ответ моделью; извлечённый текст и вопросы передаются Яндексу, вызовы платные |

Для Яндекса задайте в локальном `.env` `CHAT_PROVIDER=yandex`,
`EMBEDDING_PROVIDER=yandex`, `YANDEX_API_KEY` и `YANDEX_FOLDER_ID`. Лимит по
умолчанию — 100 ₽ за сутки UTC по оценке приложения, а не гарантия суммы Billing.
Смена модели векторизации требует переиндексации.

Один пользователь, без авторизации. Файл — до 10 MiB, PDF — с текстовым слоем,
без OCR. Вопрос — до 4000 байт, до 20 выбранных документов. Ответ проверяйте
по источникам. [Контракт API](api/openapi.yaml) также доступен на `/openapi.yaml`.

## Локальные модели без ключей

Из корня проекта в PowerShell 7 запустите отдельный стенд. Нужен Docker
с Linux-контейнерами и поддержкой `!override` в Compose.

```powershell
pwsh -NoProfile -File scripts/local.ps1
```

Первый запуск загружает образ Ollama и около 2 ГБ весов. На диске нужен
запас также для образов и сборки. Скрипт запускает проект `docmind-local`
с отдельной БД и файлами. Он читает `.env.example`. Ключи из рабочего
`.env` не нужны. Веса остаются в томе `docmind_ollama_models`.
После загрузки моделей контейнер Ollama для обработки документов работает
только во внутренней сети. Его порт и порт PostgreSQL не публикуются.

Откройте [локальный DocMind](http://127.0.0.1:18082), загрузите
[schedule.md](examples/demo/schedule.md) и дождитесь готовности.
Спросите «Когда начинается регистрация?» и проверьте время 09:30 по ссылке.
Затем спросите «Сколько стоит парковка?». В расписании цены нет.
Ожидается отказ без ссылок. Проверяйте ответы по документам, особенно
если вопрос допускает несколько трактовок. Счётчик расходов относится
только к платным вызовам Яндекса.

Остановить стенд с сохранением документов, индекса и моделей можно командой

```powershell
pwsh -NoProfile -File scripts/local.ps1 -Stop
```

Для запуска без PowerShell выполните `docker volume create docmind_ollama_models`,
затем `docker compose -p docmind-local --env-file .env.example -f deploy/docker-compose.yml -f deploy/compose.local.yml up -d --build`.
Для остановки замените `up -d --build` на `down`.

Поиск использует [Qwen3 Embedding 0.6B](https://ollama.com/library/qwen3-embedding:0.6b)
и 256 измерений, ответы формирует [Qwen3 1.7B](https://ollama.com/library/qwen3:1.7b).
На CPU переключение моделей занимает время. Чтобы сменить модель, задайте
`OLLAMA_CHAT_MODEL` или `OLLAMA_EMBEDDING_MODEL` в окружении до запуска.
Нужны локальные модели с поддержкой [JSON Schema](https://docs.ollama.com/api/chat)
и [заданной размерности векторов](https://docs.ollama.com/api/embed) соответственно.
Если заменили веса энкодера под прежним именем, измените `EMBEDDING_SPACE_EPOCH`.
После смены энкодера переиндексируйте документы.

При запуске Go без Compose укажите `CHAT_PROVIDER=local` и
`EMBEDDING_PROVIDER=local`. По умолчанию адаптер обращается к
`OLLAMA_URL=http://127.0.0.1:11434`. Загрузите модели заранее и отключите
облачные функции Ollama. Для медленного CPU используйте тайм-ауты из
[конфигурации стенда](deploy/compose.local.yml).

## Проверки

Для локальных команд нужны Node.js, Docker и PowerShell 7:

```powershell
node --test tests/frontend/workspace.test.js tests/frontend/usage.test.js
docker build --target test .
pwsh -NoProfile -File scripts/evaluate.ps1
```

На [`f336373`](https://github.com/eclipse-vlr/docmind/commit/f3363736fb8bc2e64b2145a99bb2d1f1bbdf9aeb)
прошли 10 тестов интерфейса и [CI](https://github.com/eclipse-vlr/docmind/actions/runs/49456145522):
Go с детектором гонок и PostgreSQL, smoke и бесплатная оценка RAG на 33
синтетических случаях. Успех команды оценки не означает правильность всех
fake-ответов; [методика](testdata/README.md) разделяет качество и ошибки запуска.

В отдельном прогоне Яндекса на [`78f7923`](https://github.com/eclipse-vlr/docmind/commit/78f7923c3c569c0006d25d9c749a51d33f8f6fe8)
проверены 37 синтетических примеров: 10/10 ожидаемых отказов, без ложных отказов
и HTTP 502. Это одна попытка на пример; качество на реальных документах не
измерено. [Результаты и ограничения](testdata/README.md#проверка-отказов-в-rag-v2).
