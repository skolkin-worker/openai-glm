# openai-glm

[![CI](https://github.com/skolkin-worker/openai-glm/actions/workflows/ci.yml/badge.svg)](https://github.com/skolkin-worker/openai-glm/actions/workflows/ci.yml)
[![Release](https://github.com/skolkin-worker/openai-glm/actions/workflows/release.yml/badge.svg)](https://github.com/skolkin-worker/openai-glm/releases)
[![Go Report Card](https://goreportcard.com/badge/github.com/skolkin-worker/openai-glm)](https://goreportcard.com/report/github.com/skolkin-worker/openai-glm)
[![Go Version](https://img.shields.io/badge/Go-1.21+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](./LICENSE)
[![Coverage](https://img.shields.io/badge/coverage-%3E80%25-brightgreen)](#)

Локальный прокси на Go, который выставляет **OpenAI-совместимый API** и проксирует
запросы в **z.ai GLM** (GLM-5.2 и другие модели GLM). Запросы/ответы идут по
стандарту OpenAI (`/v1/chat/completions`, `/v1/responses`, `/v1/models`) — поэтому
любой клиент, умеющий OpenAI API (OpenAI SDK, curl, Continue, Cline, LiteLLM, Codex
CLI и т.п.), работает с GLM без изменений, просто поменяв `base_url` и `api_key`.

> Только стандартная библиотека Go — **никаких внешних зависимостей**.

## Возможности

- OpenAI-совместимые эндпоинты:
  - `POST /v1/chat/completions` (Chat Completions API),
  - `POST /v1/responses` (Responses API — для клиентов на новом API, напр. Codex CLI / новых OpenAI SDK),
  - `GET /v1/models`.
- Поддержка **стриминга** (SSE, `stream: true`) и обычных ответов на обоих эндпоинтах.
- Маппинг моделей: OpenAI-имена (`gpt-4o` ...) → реальные модели GLM.
- Принудительная модель (`FORCE_MODEL`) — все запросы идут на одну модель.
- Совместимость параметров: `temperature`/`top_p` зажимаются в диапазоны z.ai
  (z.ai принимает `temperature` ∈ [0,1], OpenAI-клиенты могут слать до 2).
- Конвертация ошибок z.ai (`{code,message}`) в формат OpenAI (`{error:{...}}`).
- **Автоопределение endpoint'а плана**: стандартный (`/paas/v4`) и Coding Plan
  (`/coding/paas/v4`) автоматически перебираются при 401/403/429 — работают оба
  типа ключей без настройки. (Ключ Coding Plan на стандартном endpoint'е отдаёт
  429 "Insufficient balance" — частая причина ошибок.) Рабочий endpoint кешируется.
- Поддержка `reasoning_effort` / `thinking` (GLM-5.x) — проходят как есть.
- Опциональная авторизация клиентов через `PROXY_API_KEY`.

## Установка

### Готовый бинарник

Скачайте сборку под свою платформу со страницы
[Releases](https://github.com/skolkin-worker/openai-glm/releases).

```bash
# пример для macOS (Apple Silicon)
curl -L https://github.com/skolkin-worker/openai-glm/releases/latest/download/openai-glm_Darwin_arm64.tar.gz | tar xz
./openai-glm
```

### Docker

```bash
docker run --rm -p 8787:8787 \
  -e ZAI_API_KEY=your-zai-api-key \
  ghcr.io/skolkin-worker/openai-glm:latest
```

Также поддерживается `docker compose`:

```yaml
services:
  openai-glm:
    image: ghcr.io/skolkin-worker/openai-glm:latest
    ports: ["8787:8787"]
    environment:
      ZAI_API_KEY: your-zai-api-key
      # PROXY_API_KEY: change-me
```

### Сборка из исходников

```bash
git clone https://github.com/skolkin-worker/openai-glm.git
cd openai-glm

# 1. задать ключ z.ai (обязательно в fixed/gated режиме; в forward берётся из запроса)
export ZAI_API_KEY=your-zai-api-key

# 2. собрать и запустить
go run .

# или собрать бинарник
go build -o openai-glm .
./openai-glm
```

Запустится на `http://localhost:8787`. Конфиг через переменные окружения
(см. [`.env.example`](./.env.example)).

## Авторизация (откуда берётся ключ z.ai)

| Режим | Когда | Поведение |
|---|---|---|
| **forward** (по умолчанию) | `ZAI_API_KEY` и `PROXY_API_KEY` не заданы | ключ берётся из `Authorization: Bearer <key>` запроса клиента и форвардится в z.ai. Клиент шлёт свой ключ GLM. |
| **fixed** | задан только `ZAI_API_KEY` | прокси всегда использует этот ключ; клиент может ничего не слать (ключ скрыт от клиентов). |
| **gated** | задан `PROXY_API_KEY` (+ `ZAI_API_KEY`) | клиент обязан прислать `Authorization: Bearer <PROXY_API_KEY>`; вверх идёт `ZAI_API_KEY`. |

Запуск без ключа и без заголовка → `401 missing_api_key`.

## Конфигурация

| Переменная | По умолчанию | Описание |
|---|---|---|
| `ZAI_API_KEY` | — | Ключ z.ai (**опционален**: в forward-режиме берётся из запроса) |
| `PORT` | `8787` | Локальный порт |
| `ZAI_BASE_URL` | `https://api.z.ai/api/paas/v4` | Upstream |
| `DEFAULT_MODEL` | `glm-5.2` | Модель, если клиент не указал |
| `FORCE_MODEL` | — | Форсировать модель для всех запросов |
| `MODEL_MAP` | — | JSON/k=v алиасы моделей (OpenAI → GLM) |
| `CLAMP_PARAMS` | `true` | Зажимать `temperature`/`top_p` в диапазоны z.ai |
| `PROXY_API_KEY` | — | Требовать этот токен от клиентов |
| `HTTP_TIMEOUT` | `0` | Таймаут upstream (0 = без лимита, для длинных стримов) |
| `DEBUG` | `false` | Подробное логирование |

## Использование

### curl (нестрим)

```bash
curl http://localhost:8787/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{
    "model": "glm-5.2",
    "messages": [
      {"role": "system", "content": "You are a helpful assistant."},
      {"role": "user", "content": "Say hi in one sentence."}
    ]
  }'
```

### curl (стриминг)

```bash
curl -N http://localhost:8787/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{
    "model": "glm-5.2",
    "stream": true,
    "messages": [{"role": "user", "content": "Count to 5."}]
  }'
```

### Python OpenAI SDK (forward-режим)

```python
from openai import OpenAI

client = OpenAI(
    api_key="<твой z.ai ключ>",     # форвардится в z.ai
    base_url="http://localhost:8787/v1",
)

resp = client.chat.completions.create(
    model="glm-5.2",
    messages=[{"role": "user", "content": "Hello!"}],
)
print(resp.choices[0].message.content)
```

### Прозрачное использование OpenAI-имён моделей

С `MODEL_MAP={"gpt-4o":"glm-5.2","gpt-4o-mini":"glm-4.5-flash"}` клиенты,
настроенные на OpenAI (`model: "gpt-4o"`), автоматически идут на нужную модель GLM.
Альтернатива — `FORCE_MODEL=glm-5.2`, тогда любой `model` заменяется на GLM-5.2.

## Health

```bash
curl http://localhost:8787/health
```

## Структура

- [`main.go`](./main.go) — запуск сервера, маршруты.
- [`config.go`](./config.go) — конфиг из окружения, разрешение моделей.
- [`proxy.go`](./proxy.go) — обработчики чата/моделей, стриминг, трансформация и конвертация ошибок.
- [`responses.go`](./responses.go) — транслятор Responses API ↔ chat completions (включая SSE).

## Лицензия

[MIT](./LICENSE) © Smirnov-L Ivan
