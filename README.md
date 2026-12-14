# DocMind

Локальный сервис на Go для вопросов по документам. Загружаете TXT, Markdown или
PDF, ждёте обработки и задаёте вопрос. Вместе с ответом сервис показывает
фрагменты источников, чтобы можно было сверить вывод с текстом.

PostgreSQL с pgvector хранит документы и индекс. Отдельный worker извлекает
текст и строит векторы; API обслуживает загрузку, поиск и веб-интерфейс.

## Запуск

Нужны Git и Docker с Compose. В PowerShell:

```powershell
git clone https://github.com/eclipse-vlr/docmind.git
cd docmind
Copy-Item .env.example .env
docker compose --env-file .env -f deploy/docker-compose.yml up -d --build
```

Откройте `http://localhost:8080`. В Linux/macOS вместо `Copy-Item` используйте
`cp`. Существующий `.env` сохраняйте при обновлении.

По умолчанию включён `fake`: ключи не нужны, внешних запросов и оплаты нет.
Он отвечает цитатами по совпадению слов. Для Alice AI задайте `CHAT_PROVIDER=yandex`,
`EMBEDDING_PROVIDER=yandex`, `YANDEX_API_KEY` и `YANDEX_FOLDER_ID` в `.env`.
В этом режиме документы и вопросы передаются Яндексу, вызовы платные.
Лимит расходов по умолчанию — 100 ₽ за день UTC; это оценка приложения по токенам.
При смене модели embeddings нужна переиндексация.

## Проверки

```powershell
node --test tests/frontend/workspace.test.js tests/frontend/usage.test.js
docker compose --env-file .env -f deploy/docker-compose.yml --profile tools run --build --rm integration
```

Для первой команды нужен Node.js. [CI](.github/workflows/ci.yml) также проверяет
Go, гонки и HTTP-сценарий с тестовыми провайдерами. [Контракт API](api/openapi.yaml)
доступен и по адресу `/openapi.yaml` работающего приложения.

Оценка поиска и ответов на 33 синтетических случаях, без оплаты:
`pwsh -NoProfile -File scripts/evaluate.ps1`. [Метрики и отчёты](testdata/README.md).

Один пользователь, без авторизации. Файл — до 10 MiB, PDF — только с текстовым
слоем, без OCR. Вопрос — до 4000 байт и 20 документов. Ответ модели нужно
проверять по источникам. Для остановки используйте Compose `down`: данные
сохранятся. `down -v` удаляет файлы и БД. Перед обновлением остановите API/worker,
сохраните БД и файлы, затем примените все миграции новой версии.
