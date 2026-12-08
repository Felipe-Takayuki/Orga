# Agente de Tarefas

Organizador pessoal de tarefas e metas com **bot no Telegram**, **dashboard web** e **lembretes automáticos**. Um único binário Go, persistência local em SQLite e deploy leve em VPS com Docker Compose + Caddy (HTTPS automático).

O agente conversa em português, cria e reorganiza tarefas, registra metas e avisa o que fez. Comandos rápidos não gastam cota de LLM; só o texto livre passa pelo modelo (gratuito, via OpenRouter).

## O que ele faz

- **Telegram**
  - `/hoje` — tarefas de hoje (com botões para concluir/adiar)
  - `/metas` — metas ativas e progresso
  - `/nova <título>` — cria tarefa (`@2026-12-20`, `!alta` opcionais)
  - `/concluir <id>` — marca tarefa como feita
  - `/ajuda` — resumo dos comandos
  - texto livre → o agente entende e executa (`create_task`, `update_task`, `complete_task`, `reschedule_task`, `create_goal`, `add_milestone`, `plan_day`, `query_tasks`)
- **Rotinas automáticas (sem LLM)**
  - 07:30 — plano do dia
  - 20:30 — check-in da noite
  - domingo 18:00 — revisão semanal
  - a cada minuto — lembretes por horário (`remind_at`)
- **Dashboard** (`https://seu-subdominio`)
  - login por senha, sessão em cookie assinado + CSRF
  - views **Hoje**, **Atrasadas**, **Metas**, **Histórico**
  - concluir/adiar linha via HTMX
  - `/healthz` para healthcheck

## Arquitetura

```
cmd/agente/main.go        subcomandos: serve | migrate | backup
internal/
  config/                 variáveis de ambiente + validação
  domain/                 tipos, datas, helpers pt-BR
  store/                  SQLite (modernc, WAL) + migrations embutidas
  agent/                  cliente OpenRouter + parsing de JSON + ações
  telegram/               bot, comandos, botões, notificador
  planner/                templates das mensagens agendadas
  scheduler/              cron + lembretes por ticker
  web/                    dashboard (net/http + html/template + HTMX)
```

Três goroutines compartilham um `*sql.DB` em SQLite/WAL: long polling do Telegram, servidor HTTP e scheduler.

## Requisitos

- Go 1.27+ (só para rodar local/testes)
- Docker + Docker Compose (produção)
- Token do bot (`@BotFather`) e API key do OpenRouter

## Rodando local

```bash
cp .env.example .env
# edite .env: DASHBOARD_PASSWORD, TELEGRAM_BOT_TOKEN, OPENROUTER_API_KEY
# para http://localhost:8080 use COOKIE_SECURE=false

make run          # ou: go run ./cmd/agente serve
# abra http://localhost:8080
```

O binário carrega o `.env` do diretório atual automaticamente (variáveis já
definidas no ambiente têm prioridade). O `docker-compose` sobrescreve
`DB_PATH`/`BACKUP_DIR` para os volumes em `/data`.

Sem `TELEGRAM_BOT_TOKEN` o dashboard sobe sozinho (bot e lembretes ficam desligados). Sem `OPENROUTER_API_KEY` o bot responde apenas comandos rápidos.

### Comandos úteis

```bash
go test ./...                    # suíte completa
make check                       # gofmt + vet + test
go run ./cmd/agente migrate      # aplica migrations
go run ./cmd/agente backup       # backup em BACKUP_DIR
go run ./cmd/agente version
```

## Deploy na VPS

1. **DNS**: aponte um subdomínio (ex.: `agente.seudominio.com`) com registro `A` para o IP da VPS. Libere as portas **80** e **443**.
2. **Projeto**:
   ```bash
   git clone <seu-repo> agente-tarefas
   cd agente-tarefas
   cp .env.example .env
   ```
3. **`.env`** (mínimo):
   ```dotenv
   DASHBOARD_PASSWORD=uma-senha-forte
   SESSION_SECRET=gere-um-segredo-aleatorio-longo
   DOMAIN=agente.seudominio.com
   TELEGRAM_BOT_TOKEN=123456:ABC...
   TELEGRAM_ALLOWED_USER_ID=seu_user_id_numerico
   OPENROUTER_API_KEY=sk-or-...
   ```
   Gere o segredo com `openssl rand -hex 32`. Descubra seu `user_id` falando com o bot e vendo o log, ou use um bot como `@userinfobot`.
4. **Subir**:
   ```bash
   docker compose up -d --build
   docker compose logs -f app
   ```
   O Caddy emite o certificado HTTPS automaticamente. Acesse `https://agente.seudominio.com`.

### Atualizar

```bash
git pull
docker compose up -d --build
```

### Backup

```bash
docker compose exec app /app/agente backup
# arquivos em volume /data/backups (host: volume agente-data)
```

Para copiar um backup do volume para o host:

```bash
docker compose cp app:/data/backups/app-AAAAMMDD-HHMMSS.db ./backup.db
```

## Variáveis de ambiente

| Variável | Obrigatória | Padrão | Descrição |
| --- | --- | --- | --- |
| `DASHBOARD_PASSWORD` | sim | — | senha do dashboard (≥8 caracteres) |
| `SESSION_SECRET` | não | derivado | segredo HMAC da sessão (≥16 caracteres) |
| `DOMAIN` | sim (deploy) | — | subdomínio servido pelo Caddy |
| `TELEGRAM_BOT_TOKEN` | não | — | token do BotFather; sem ele o bot não sobe |
| `TELEGRAM_ALLOWED_USER_ID` | recomendado | `0` | user_id autorizado; `0` aceita qualquer um |
| `OPENROUTER_API_KEY` | não | — | chave do OpenRouter |
| `OPENROUTER_MODELS` | não | descoberta | lista fixa `a/b,c/d`; vazio descobre modelos grátis |
| `OPENROUTER_BASE_URL` | não | `https://openrouter.ai/api/v1` | endpoint compatível |
| `TZ` | não | `America/Sao_Paulo` | fuso das rotinas e datas |
| `DB_PATH` | não | `data/app.db` | caminho do SQLite (container: `/data/app.db`) |
| `BACKUP_DIR` | não | `data/backups` | destino dos backups |
| `LISTEN_ADDR` | não | `:8080` | endereço do dashboard |
| `COOKIE_SECURE` | não | `true` | exige HTTPS no cookie; use `false` só em local |
| `LOG_LEVEL` | não | `info` | `debug`/`info`/`warn`/`error` |

Segredos ficam **apenas** no `.env` (ignorado pelo git).

## Modelo de dados

- `goals` — metas (`target_date`, `status`)
- `milestones` — marcos de cada meta
- `tasks` — tarefas (`due_date`, `remind_at`, `priority`, `status`, `goal_id`)
- `messages` — histórico da conversa (contexto do LLM)
- `schema_migrations` — controle de migrations

Datas locais em `YYYY-MM-DD`; timestamps em RFC3339 UTC. SQLite em modo WAL com uma única conexão de escrita.

## Segurança

- allowlist por `TELEGRAM_ALLOWED_USER_ID`
- dashboard com senha, cookie `HttpOnly` assinado por HMAC e token CSRF em todo POST
- headers `X-Content-Type-Options`, `Content-Security-Policy`, `Referrer-Policy`
- container roda como usuário sem privilégios (`uid 10001`), sem CGO
- TLS terminado no Caddy

## Limitações

- um único usuário (pessoal), sem multiusuário
- sem integrações externas (calendário, e-mail etc.)
- o modelo gratuito do OpenRouter pode variar em disponibilidade/latência; há fallback entre modelos e mensagem amigável em falha
