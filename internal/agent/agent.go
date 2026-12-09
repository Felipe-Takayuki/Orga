// Package agent conversa com o LLM, entende a intenção do usuário e executa
// ações sobre tarefas e metas, sempre em português.
package agent

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"agente-tarefas/internal/domain"
	"agente-tarefas/internal/store"
)

// Agent orquestra contexto, chamada ao LLM e execução das ações.
type Agent struct {
	st  *store.Store
	llm *Client
	loc *time.Location
	log *slog.Logger
	now func() time.Time
}

// New cria o agente. loc define o fuso das datas e now pode ser trocado em testes.
func New(st *store.Store, llm *Client, loc *time.Location, log *slog.Logger) *Agent {
	if loc == nil {
		loc = time.Local
	}
	if log == nil {
		log = slog.Default()
	}
	return &Agent{
		st:  st,
		llm: llm,
		loc: loc,
		log: log,
		now: time.Now,
	}
}

// SetClock permite injetar um relógio determinístico nos testes.
func (a *Agent) SetClock(now func() time.Time) {
	if now != nil {
		a.now = now
	}
}

// ProgressFunc recebe atualizações de estágio durante o processamento do agente.
type ProgressFunc func(stage, label string)

// Handle processa uma mensagem livre do usuário e devolve o texto a enviar.
func (a *Agent) Handle(ctx context.Context, chatID int64, text string) (string, error) {
	return a.HandleWithProgress(ctx, chatID, text, nil)
}

// HandleWithProgress processa uma mensagem emitindo estágios reais para interfaces interativas.
func (a *Agent) HandleWithProgress(ctx context.Context, chatID int64, text string, progress ProgressFunc) (string, error) {
	emit := func(stage, label string) {
		if progress != nil {
			progress(stage, label)
		}
	}

	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("mensagem vazia")
	}
	if err := a.st.SaveMessage(ctx, chatID, "user", text); err != nil {
		a.log.Warn("não foi possível salvar mensagem do usuário", "erro", err)
	}

	emit("reading", "Lendo suas tarefas e metas…")
	history, err := a.st.RecentMessages(ctx, chatID, 8)
	if err != nil {
		a.log.Warn("não foi possível carregar histórico", "erro", err)
	}
	if n := len(history); n > 0 && history[n-1].Role == "user" && history[n-1].Content == text {
		history = history[:n-1]
	}

	now := a.now().In(a.loc)
	messages := []ChatMessage{
		{Role: "system", Content: a.systemPrompt(now)},
		{Role: "user", Content: a.buildContext(ctx, now, history, text)},
	}

	emit("thinking", "Pensando na melhor resposta…")
	raw, err := a.llm.Chat(ctx, messages)
	if err != nil {
		a.log.Error("falha ao consultar o LLM", "erro", err)
		reply := "⚠️ Não consegui falar com o modelo agora. Tente novamente em instantes."
		a.saveAssistant(ctx, chatID, reply)
		return reply, nil
	}

	resp, err := parseResponse(raw)
	if err != nil {
		a.log.Warn("resposta inválida; tentando reparo", "erro", err)
		emit("repairing", "Ajustando os detalhes da resposta…")
		resp, raw, err = a.repair(ctx, messages, raw, err)
		if err != nil {
			a.log.Error("reparo falhou", "erro", err)
			reply := sanitizeReply(raw)
			if reply == "" {
				reply = "⚠️ Não consegui interpretar a resposta do modelo. Pode repetir o pedido?"
			}
			a.saveAssistant(ctx, chatID, reply)
			return reply, nil
		}
	}

	if len(resp.Actions) == 0 && looksLikeCreateRequest(text) && asksToClarifyDue(resp.Reply) {
		emit("repairing", "Ajustando os detalhes da resposta…")
	}
	resp, raw = a.maybeCreateAnyway(ctx, messages, raw, resp, text)

	if len(resp.Actions) > 0 {
		emit("acting", "Aplicando mudanças na agenda…")
	}
	lines := a.Execute(ctx, resp.Actions)
	parts := make([]string, 0, 2)
	if reply := sanitizeReply(resp.Reply); reply != "" {
		parts = append(parts, reply)
	}
	if len(lines) > 0 {
		parts = append(parts, strings.Join(lines, "\n"))
	}
	final := strings.TrimSpace(strings.Join(parts, "\n\n"))
	if final == "" {
		final = "Não tenho certeza do que fazer com isso. Pode reformular?"
	}
	final = clipRunes(final, 3800)
	a.saveAssistant(ctx, chatID, final)
	return final, nil
}

func (a *Agent) repair(ctx context.Context, messages []ChatMessage, raw string, parseErr error) (Response, string, error) {
	fix := append([]ChatMessage{}, messages...)
	if looksLikeJSONPayload(raw) {
		// Evita devolver JSON truncado como turno anterior, o que induz o modelo a
		// continuar do meio em vez de gerar o objeto completo do zero.
		fix = append(fix, ChatMessage{
			Role: "user",
			Content: "Sua resposta anterior veio em JSON incompleto ou inválido (" + parseErr.Error() +
				"). Responda novamente do zero APENAS com um único objeto JSON completo e válido, com \"reply\" curto (1 a 2 frases em linguagem natural), sem markdown e sem comentários.",
		})
	} else {
		fix = append(fix,
			ChatMessage{Role: "assistant", Content: raw},
			ChatMessage{Role: "user", Content: "Sua resposta anterior não era o JSON esperado (" + parseErr.Error() +
				"). Responda novamente APENAS com o objeto JSON, sem markdown e sem comentários."},
		)
	}
	newRaw, err := a.llm.Chat(ctx, fix)
	if err != nil {
		return Response{}, raw, err
	}
	resp, err := parseResponse(newRaw)
	if err != nil {
		return Response{}, newRaw, err
	}
	return resp, newRaw, nil
}

func (a *Agent) saveAssistant(ctx context.Context, chatID int64, content string) {
	if err := a.st.SaveMessage(ctx, chatID, "assistant", content); err != nil {
		a.log.Warn("não foi possível salvar resposta", "erro", err)
	}
}

func (a *Agent) systemPrompt(now time.Time) string {
	weekday := weekdayPT(now.Weekday())
	tomorrow := now.AddDate(0, 0, 1).Format(domain.DateLayout)
	return fmt.Sprintf(`Você é o Orga, assistente pessoal de tarefas e metas. Fale português do Brasil: direto, acolhedor e sem jargão.

Hoje é %s, %s (%s). Responda SEMPRE com um único objeto JSON, sem texto fora dele, no formato:
{"reply": "mensagem ao usuário", "actions": [{"type": "...", ...}]}

Regras:
- "reply" é o que o usuário lê além do resultado das ações. Use no máximo 3 frases.
- Qualquer criação, conclusão, alteração, reagendamento ou meta DEVE vir com a ação correspondente. Nunca diga que fez algo sem a ação.
- Datas no formato AAAA-MM-DD. Horas no formato HH:MM, no fuso local. Resolva datas relativas ("hoje", "amanhã", "sexta") para a data concreta.
- Em create_task, due_date e due_time são OPCIONAIS. Se o usuário citar uma data ("hoje", "amanhã", "sexta"), crie a tarefa NA MESMA RESPOSTA com essa due_date e sem due_time. NUNCA pergunte o horário para criar uma tarefa; o horário só existe se o usuário disser.
- Só pergunte alguma coisa se o título for vago (ex.: "cria uma tarefa" sem dizer o quê). Se já dá para saber o que fazer, execute a ação.
- Use apenas IDs que aparecem no contexto. Se o ID não estiver claro, pergunte no reply.
- Títulos de tarefa: curtos, no infinitivo, específicos. Não invente informações.
- Se o usuário só conversar, devolva reply e actions vazio.

Ações disponíveis:
- create_task: title, due_date?, due_time?, priority? ("alta"|"média"|"baixa"), goal_id?, goal_title?, notes?, estimate_min?, remind? (bool)
- update_task: id, title?, notes?, priority?, due_date?, due_time?, goal_id? (0 remove a meta), remind?
- complete_task: id
- reschedule_task: id, due_date, due_time?
- create_goal: title, description?, target_date?
- update_goal: id, title?, description?, target_date?, status? ("active"|"done"|"archived")
- add_milestone: goal_id? ou goal_title?, title, due_date?
- plan_day: date? — organiza e mostra o plano do dia, sem alterar dados
- query_tasks: query ("hoje"|"atrasadas"|"semana"|"todas")

Exemplos:
Usuário: "marca dentista amanhã às 15h"
{"reply":"Marquei o dentista amanhã às 15h.","actions":[{"type":"create_task","title":"Ir ao dentista","due_date":"%s","due_time":"15:00","priority":"alta"}]}
Usuário: "fazer tarefa kumon hoje"
{"reply":"Criei a tarefa de Kumon para hoje.","actions":[{"type":"create_task","title":"Fazer tarefa Kumon","due_date":"%s"}]}
Usuário: "criar tarefa comprar pão"
{"reply":"Anotei.","actions":[{"type":"create_task","title":"Comprar pão"}]}
Usuário: "o que tenho hoje?"
{"reply":"Veja o seu dia:","actions":[{"type":"query_tasks","query":"hoje"}]}
Usuário: "concluí a 12"
{"reply":"Boa! Menos uma.","actions":[{"type":"complete_task","id":12}]}`,
		weekday, now.Format(domain.DateLayout), a.loc.String(), tomorrow, now.Format(domain.DateLayout))
}

// maybeCreateAnyway cobre modelos fracos que, mesmo com a instrução de criar,
// devolvem uma pergunta sobre data/horário sem executar ação. Faz no máximo uma
// nova tentativa e, se ainda assim não houver ação, cria a tarefa pela via
// determinística a partir do texto do usuário.
func (a *Agent) maybeCreateAnyway(ctx context.Context, messages []ChatMessage, raw string, resp Response, text string) (Response, string) {
	if len(resp.Actions) > 0 || !looksLikeCreateRequest(text) || !asksToClarifyDue(resp.Reply) {
		return resp, raw
	}

	fix := append(append([]ChatMessage{}, messages...),
		ChatMessage{Role: "assistant", Content: raw},
		ChatMessage{Role: "user", Content: "Não pergunte data nem horário: ambos são opcionais em create_task. " +
			"Crie a tarefa agora com o que já sabe. Se citei 'hoje', 'amanhã' ou um dia da semana, use a data correspondente e deixe due_time vazio. " +
			"Responda apenas com o objeto JSON."},
	)
	if newRaw, err := a.llm.Chat(ctx, fix); err == nil {
		if r2, err := parseResponse(newRaw); err == nil && len(r2.Actions) > 0 {
			return r2, newRaw
		}
	}

	title := titleFromRequest(text)
	if title == "" {
		return resp, raw
	}
	a.log.Warn("modelo insistiu em pedir data/hora; criando tarefa pela via direta", "texto", clipRunes(text, 120))
	act := Action{Type: "create_task", Title: &title}
	if date, ok := relativeDate(text, a.now().In(a.loc)); ok {
		act.DueDate = &date
	}
	if tm, ok := timeFromRequest(text); ok {
		act.DueTime = &tm
	}
	return Response{Actions: []Action{act}}, raw
}

func (a *Agent) buildContext(ctx context.Context, now time.Time, history []store.Message, text string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Contexto atual (agora: %s, %s):\n", now.Format(domain.DateLayout+" "+domain.TimeLayout), a.loc.String())
	fmt.Fprintf(&b, "Hoje: %s (%s). Amanhã: %s.\n", now.Format(domain.DateLayout), weekdayPT(now.Weekday()), now.AddDate(0, 0, 1).Format(domain.DateLayout))

	today := now.Format(domain.DateLayout)
	stats, err := a.st.Snapshot(ctx, today, startOfWeek(now).Format(domain.DateLayout))
	if err != nil {
		a.log.Warn("não foi possível calcular resumo", "erro", err)
	} else {
		fmt.Fprintf(&b, "Resumo: %d abertas, %d atrasadas, %d para hoje, %d concluídas hoje, %d metas ativas.\n",
			stats.Open, stats.Overdue, stats.DueToday, stats.DoneToday, stats.ActiveGoals)
	}

	b.WriteString("\nTarefas abertas:\n")
	tasks, err := a.st.ListOpenTasks(ctx, 30)
	if err != nil {
		a.log.Warn("não foi possível listar tarefas", "erro", err)
	}
	if len(tasks) == 0 {
		b.WriteString("(nenhuma)\n")
	}
	for _, t := range tasks {
		b.WriteString(taskLine(t, now))
		b.WriteByte('\n')
	}

	b.WriteString("\nMetas ativas:\n")
	goals, err := a.st.ListGoals(ctx, domain.GoalActive, 8)
	if err != nil {
		a.log.Warn("não foi possível listar metas", "erro", err)
	}
	if len(goals) == 0 {
		b.WriteString("(nenhuma)\n")
	}
	for _, g := range goals {
		fmt.Fprintf(&b, "• #%d %s — %d%% (%d/%d tarefas)", g.ID, g.Title, g.ProgressPercent(), g.DoneTasks, g.TotalTasks)
		if g.TargetDate != "" {
			fmt.Fprintf(&b, ", alvo %s", domain.DateBR(g.TargetDate))
		}
		b.WriteByte('\n')
	}

	if len(history) > 0 {
		b.WriteString("\nHistórico recente:\n")
		for _, m := range history {
			role := "Usuário"
			content := strings.TrimSpace(m.Content)
			if m.Role == "assistant" {
				role = "Orga"
				content = sanitizeReply(content)
				if content == "" {
					continue
				}
			}
			fmt.Fprintf(&b, "%s: %s\n", role, clipRunes(content, 400))
		}
	}

	b.WriteString("\nMensagem do usuário:\n")
	b.WriteString(text)
	return b.String()
}

// startOfWeek devolve a segunda-feira da semana de t, no mesmo fuso.
func startOfWeek(t time.Time) time.Time {
	t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	offset := (int(t.Weekday()) + 6) % 7 // segunda = 0
	return t.AddDate(0, 0, -offset)
}

var weekdaysPT = [...]string{
	"domingo", "segunda-feira", "terça-feira", "quarta-feira",
	"quinta-feira", "sexta-feira", "sábado",
}

func weekdayPT(d time.Weekday) string {
	if int(d) < 0 || int(d) >= len(weekdaysPT) {
		return ""
	}
	return weekdaysPT[d]
}

func clipRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
