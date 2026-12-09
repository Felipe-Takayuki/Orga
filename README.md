<div align="center">

<img src="internal/web/static/favicon.svg" width="76" height="76" alt="Orga" />

# Orga

**Seu organizador pessoal de tarefas e metas — privado, leve e 100% self-hosted.**

Converse em português pelo **chat web** ou pelo **Telegram**, acompanhe metas no **dashboard** e receba **lembretes automáticos** sem depender de nuvem proprietária.

[![Go](https://img.shields.io/badge/Go-1.27+-1C1A17?style=flat-square&logo=go&logoColor=DF9F4F)](https://go.dev/)
[![SQLite](https://img.shields.io/badge/SQLite-WAL_Zero--CGO-1C1A17?style=flat-square&logo=sqlite&logoColor=DF9F4F)](https://sqlite.org/)
[![Docker](https://img.shields.io/badge/Docker-Compose-1C1A17?style=flat-square&logo=docker&logoColor=DF9F4F)](./docker-compose.yml)
[![Self-Hosted](https://img.shields.io/badge/Self--Hosted-Single_Binary-B96B23?style=flat-square)](#deploy-em-vps-docker)
[![License: MIT](https://img.shields.io/badge/Licen%C3%A7a-MIT-B96B23?style=flat-square)](./LICENSE)

[Recursos](#recursos) · [Início Rápido](#início-rápido) · [Deploy em VPS](#deploy-em-vps-docker) · [Arquitetura](#arquitetura) · [Configuração](#variáveis-de-ambiente)

</div>

---

## Por que o Orga?

A maioria dos organizadores exige assinaturas, envia sua rotina para servidores de terceiros ou depende de pilhas pesadas para rodar. O **Orga** cabe em **um único binário Go com SQLite embutido** e roda em qualquer VPS pequena ou máquina pessoal:

- **Linguagem natural de verdade** — diga *"marca dentista amanhã às 15h"* ou *"cria 3 treinos físicos na semana"* e o agente organiza, agenda e confirma em português.
- **Economia de cota de IA** — comandos rápidos (`/hoje`, `/metas`, `/nova`, `/concluir`) e rotinas agendadas funcionam **sem gastar tokens de LLM**. Apenas texto livre passa pelo OpenRouter (com descoberta automática de modelos gratuitos e fallback entre modelos).
- **Seus dados ficam com você** — banco SQLite em arquivo único (`WAL`), backups em um comando e container rodando sem privilégios (`uid 10001`).

---

## Recursos

<table>
  <tr>
    <td width="50%" valign="top">
      <h3>💬 Conversa Web & Dashboard</h3>
      <ul>
        <li><strong>Aba Conversa</strong> (<code>/conversa</code>): chat em tempo real com streaming SSE de progresso, comandos rápidos, sugestões iniciais e cards interativos das tarefas citadas.</li>
        <li><strong>Visões dedicadas</strong>: <strong>Hoje</strong> (<code>/hoje</code>), <strong>Atrasadas</strong> (<code>/atrasadas</code>), <strong>Metas</strong> (<code>/metas</code>) e <strong>Histórico</strong> (<code>/historico</code>).</li>
        <li><strong>Ações instantâneas</strong>: conclua ou adie tarefas em +1 dia com HTMX sem recarregar a página.</li>
        <li><strong>Tema claro &amp; escuro</strong>: alternância imediata com preferência persistida.</li>
      </ul>
    </td>
    <td width="50%" valign="top">
      <h3>🤖 Telegram & Rotinas Automáticas</h3>
      <ul>
        <li><strong>Comandos rápidos (sem LLM)</strong>: <code>/hoje</code> (com botões inline para concluir/adiar), <code>/metas</code>, <code>/nova &lt;título&gt;</code> (<code>@AAAA-MM-DD</code>, <code>!alta</code>), <code>/concluir &lt;id&gt;</code> e <code>/ajuda</code>.</li>
        <li><strong>Texto livre com ações</strong>: <code>create_task</code>, <code>update_task</code>, <code>complete_task</code>, <code>reschedule_task</code>, <code>create_goal</code>, <code>add_milestone</code>, <code>plan_day</code> e <code>query_tasks</code>.</li>
        <li><strong>Agenda automática (sem LLM)</strong>: plano do dia às <code>07:30</code>, check-in da noite às <code>20:30</code>, revisão semanal aos domingos às <code>18:00</code> e lembretes por horário (<code>remind_at</code>) a cada minuto.</li>
      </ul>
    </td>
  </tr>
</table>

---

## Início Rápido

### Rodando local (Go 1.27+)

```bash
git clone https://github.com/Felipe-Takayuki/Orga.git
cd Orga
cp .env.example .env
```

Edite o `.env` com sua senha e chaves (para rodar em `http://localhost:8080`, defina `COOKIE_SECURE=false`):

```bash
make run          # ou: go run ./cmd/agente serve
```

Acesse **`http://localhost:8080`** e entre com a senha configurada em `DASHBOARD_PASSWORD`.

> **Modo mínimo:** sem `TELEGRAM_BOT_TOKEN`, o dashboard e o chat web sobem normalmente. Sem `OPENROUTER_API_KEY`, o bot continua respondendo aos comandos rápidos (`/hoje`, `/metas`, `/nova`, `/concluir`).

### Comandos de desenvolvimento

```bash
make check                       # formatação (gofmt) + go vet + testes
go test ./...                    # suíte completa de testes
go run ./cmd/agente migrate      # aplica migrations do SQLite
go run ./cmd/agente backup       # gera snapshot consistente em BACKUP_DIR
go run ./cmd/agente version      # exibe versão do binário
```

---

## Deploy em VPS (Docker)

O `docker-compose.yml` suporta dois modos de exposição HTTPS:

- **Túnel reverso (padrão)** — Cloudflare Tunnel, Tailscale Funnel ou nginx externo apontando para `http://localhost:${HTTP_PORT:-8085}`.
- **Caddy integrado (`--profile caddy`)** — sobe o Caddy na porta `80`/`443` com certificado HTTPS automático para `DOMAIN`.

### 1. Preparar o ambiente

```bash
git clone https://github.com/Felipe-Takayuki/Orga.git
cd Orga
cp .env.example .env
```

Preencha o mínimo no `.env`:

```dotenv
DASHBOARD_PASSWORD=uma-senha-forte
SESSION_SECRET=gere-com-openssl-rand-hex-32
DOMAIN=orga.seudominio.com        # apenas se usar --profile caddy
HTTP_PORT=8085                    # apenas no modo túnel reverso
TELEGRAM_BOT_TOKEN=123456:ABC...
TELEGRAM_ALLOWED_USER_ID=seu_user_id_numerico
OPENROUTER_API_KEY=sk-or-...
```

> Gere `SESSION_SECRET` com `openssl rand -hex 32`. Para descobrir seu `TELEGRAM_ALLOWED_USER_ID`, envie uma mensagem ao bot e confira os logs ou use `@userinfobot`.

### 2. Subir o serviço

```bash
# Modo túnel reverso (publica HTTP_PORT no host)
docker compose up -d --build

# Ou modo Caddy com HTTPS automático na VPS
docker compose --profile caddy up -d --build

docker compose logs -f app
```

### Atualizar e fazer backup

```bash
# Atualizar versão
git pull
docker compose up -d --build

# Gerar backup dentro do volume /data/backups
docker compose exec app /app/agente backup

# Copiar backup do volume para o host
docker compose cp app:/data/backups/app-AAAAMMDD-HHMMSS.db ./backup.db
```

---

## Arquitetura

Três goroutines compartilham o mesmo `*sql.DB` em SQLite/WAL: o long polling do Telegram, o servidor HTTP do dashboard e o scheduler de rotinas/lembretes.

```text
cmd/agente/main.go            entrypoint CLI (serve | migrate | backup | version)
deploy/Caddyfile              proxy reverso com TLS automático (perfil caddy)
internal/
  config/                     carregamento de .env, variáveis e validação
  domain/                     entidades, prioridades, datas relativas pt-BR
  store/                      SQLite (modernc, WAL, 1 writer) + migrations SQL
  agent/                      cliente OpenRouter, parser resiliente e executor de ações
  telegram/                   bot, comandos, botões inline e notificador
  planner/                    gerador de plano do dia, check-in e revisão semanal
  scheduler/                  cron diário/semanal + ticker de lembretes por minuto
  web/                        dashboard + chat SSE (net/http, html/template, HTMX)
```

---

## Variáveis de ambiente

| Variável | Obrigatória | Padrão | Descrição |
| --- | --- | --- | --- |
| `DASHBOARD_PASSWORD` | sim | — | Senha de acesso ao dashboard (≥ 8 caracteres) |
| `SESSION_SECRET` | não | derivado | Segredo HMAC-SHA256 da sessão (≥ 16 caracteres) |
| `DOMAIN` | sim (Caddy) | — | Subdomínio servido pelo Caddy no perfil `caddy` |
| `HTTP_PORT` | não | `8085` | Porta publicada no host no modo túnel reverso |
| `TELEGRAM_BOT_TOKEN` | não | — | Token do `@BotFather`; vazio desliga o bot |
| `TELEGRAM_ALLOWED_USER_ID` | recomendado | `0` | ID numérico autorizado no Telegram (`0` aceita qualquer usuário) |
| `OPENROUTER_API_KEY` | não | — | Chave da API do OpenRouter |
| `OPENROUTER_MODELS` | não | descoberta | Lista separada por vírgula; vazio descobre modelos gratuitos |
| `OPENROUTER_BASE_URL` | não | `https://openrouter.ai/api/v1` | Endpoint compatível com OpenAI Chat Completions |
| `TZ` | não | `America/Sao_Paulo` | Fuso horário das rotinas e resolução de datas |
| `DB_PATH` | não | `data/app.db` | Caminho do SQLite (no container: `/data/app.db`) |
| `BACKUP_DIR` | não | `data/backups` | Diretório de destino dos snapshots |
| `LISTEN_ADDR` | não | `:8080` | Endereço HTTP interno da aplicação |
| `COOKIE_SECURE` | não | `true` | Exige HTTPS no cookie de sessão (`false` apenas em HTTP local) |
| `LOG_LEVEL` | não | `info` | Nível de log (`debug`, `info`, `warn`, `error`) |

Segredos ficam **apenas** no `.env` (ignorado pelo `.gitignore` e `.dockerignore`).

---

## Modelo de dados & Segurança

**Tabelas SQLite (`migrations/0001_init.sql`):** `goals`, `milestones`, `tasks`, `messages` e `schema_migrations`. Datas locais seguem `YYYY-MM-DD` e timestamps são persistidos em RFC3339 UTC.

**Camadas de proteção:**
- Allowlist por `TELEGRAM_ALLOWED_USER_ID` em comandos, mensagens e callbacks.
- Sessão web por senha, cookie `HttpOnly` assinado com HMAC e validação de token CSRF em todo `POST`.
- Cabeçalhos `X-Content-Type-Options`, `Content-Security-Policy` e `Referrer-Policy`.
- Imagem Docker multi-stage sem CGO rodando como usuário não privilegiado (`uid 10001`), com healthcheck em `/healthz`.

---

## Limitações conhecidas

- Projetado para uso pessoal (usuário único), sem multi-tenancy.
- Sem sincronização externa nativa com Google Calendar, e-mail ou CalDAV.
- Modelos gratuitos do OpenRouter podem variar em disponibilidade e latência; o cliente rotaciona fallbacks automaticamente e garante respostas sempre em linguagem natural.

---

<div align="center">
  Distribuído sob a <a href="./LICENSE">Licença MIT</a>.
</div>
