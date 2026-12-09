package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"agente-tarefas/internal/agent"
	"agente-tarefas/internal/domain"
	"agente-tarefas/internal/store"
)

// webChatID identifica o histórico de conversa exclusivo da aba web,
// isolado dos chat_ids positivos do Telegram.
const webChatID int64 = -1

const maxChatMessageRunes = 2000

// ChatAgent abstrai o agente conversacional para a aba web e testes.
type ChatAgent interface {
	HandleWithProgress(ctx context.Context, chatID int64, text string, progress agent.ProgressFunc) (string, error)
}

type chatResult struct {
	Reply   string
	Tasks   []domain.Task
	Mutated bool
}

type sseStatusPayload struct {
	Stage string `json:"stage"`
	Label string `json:"label"`
}

type sseDonePayload struct {
	Reply     string `json:"reply"`
	TasksHTML string `json:"tasks_html"`
	Time      string `json:"time"`
	Mutated   bool   `json:"mutated"`
}

func (s *Server) handleChatPage(w http.ResponseWriter, r *http.Request) {
	sess, _ := s.session(r)
	data := s.baseData(r, sess, "Conversa", "chat")

	msgs, err := s.st.RecentMessages(r.Context(), webChatID, 40)
	if err != nil {
		s.fail(w, "carregar conversa", err)
		return
	}
	data.Messages = msgs
	s.render(w, "chat", data)
}

func (s *Server) handleChatClear(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(r)
	if !ok || !s.checkCSRF(r, sess) {
		http.Error(w, "csrf inválido", http.StatusForbidden)
		return
	}
	if err := s.st.ClearMessages(r.Context(), webChatID); err != nil {
		s.fail(w, "limpar conversa", err)
		return
	}
	http.Redirect(w, r, "/conversa", http.StatusSeeOther)
}

func (s *Server) handleChatStream(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(r)
	if !ok || !s.checkCSRF(r, sess) {
		http.Error(w, "csrf inválido", http.StatusForbidden)
		return
	}

	text := strings.TrimSpace(r.PostFormValue("mensagem"))
	if text == "" {
		http.Error(w, "mensagem vazia", http.StatusBadRequest)
		return
	}
	if runes := []rune(text); len(runes) > maxChatMessageRunes {
		text = string(runes[:maxChatMessageRunes])
	}

	wantsSSE := strings.Contains(r.Header.Get("Accept"), "text/event-stream")
	if !wantsSSE {
		_, err := s.processChatMessage(r.Context(), text, nil)
		if err != nil {
			s.fail(w, "processar conversa", err)
			return
		}
		http.Redirect(w, r, "/conversa", http.StatusSeeOther)
		return
	}

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(120 * time.Second))

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")

	sse := &sseWriter{w: w, flush: func() { _ = rc.Flush() }}
	sse.sendEvent("status", sseStatusPayload{Stage: "reading", Label: "Recebendo sua mensagem…"})

	stopPing := make(chan struct{})
	var pingWG sync.WaitGroup
	pingWG.Add(1)
	go func() {
		defer pingWG.Done()
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopPing:
				return
			case <-r.Context().Done():
				return
			case <-ticker.C:
				sse.ping()
			}
		}
	}()

	res, err := s.processChatMessage(r.Context(), text, func(stage, label string) {
		sse.sendEvent("status", sseStatusPayload{Stage: stage, Label: label})
	})

	close(stopPing)
	pingWG.Wait()

	if err != nil {
		s.log.Error("erro na conversa web", "erro", err)
		sse.sendEvent("error", map[string]string{
			"message": "Não consegui responder agora. Tente novamente em instantes.",
		})
		return
	}

	tasksHTML := s.renderChatTasks(res.Tasks, sess)
	sse.sendEvent("done", sseDonePayload{
		Reply:     res.Reply,
		TasksHTML: tasksHTML,
		Time:      s.now().In(s.loc).Format("15:04"),
		Mutated:   res.Mutated,
	})
}

type sseWriter struct {
	mu    sync.Mutex
	w     http.ResponseWriter
	flush func()
}

func (s *sseWriter) sendEvent(name string, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", name, b)
	s.flush()
}

func (s *sseWriter) ping() {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.w.Write([]byte(": ping\n\n"))
	s.flush()
}

func (s *Server) processChatMessage(ctx context.Context, text string, progress agent.ProgressFunc) (chatResult, error) {
	emit := func(stage, label string) {
		if progress != nil {
			progress(stage, label)
		}
	}

	fields := strings.Fields(text)
	if len(fields) > 0 && strings.HasPrefix(fields[0], "/") {
		cmd := strings.ToLower(fields[0])
		if base, _, ok := strings.Cut(cmd, "@"); ok {
			cmd = base
		}
		args := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))

		switch cmd {
		case "/start", "/ajuda":
			emit("reading", "Preparando comandos rápidos…")
			return s.saveQuickExchange(ctx, text, chatHelpText(), nil, false), nil
		case "/hoje":
			emit("reading", "Consultando tarefas de hoje…")
			return s.quickToday(ctx, text)
		case "/metas":
			emit("reading", "Consultando metas ativas…")
			return s.quickGoals(ctx, text)
		case "/nova":
			emit("acting", "Criando tarefa na agenda…")
			return s.quickNewTask(ctx, text, args)
		case "/concluir":
			emit("acting", "Concluindo tarefa…")
			return s.quickCompleteTask(ctx, text, args)
		}
	}

	if s.ag == nil {
		reply := "A IA ainda não está configurada (OPENROUTER_API_KEY ausente). Você pode usar os comandos rápidos /hoje, /metas, /nova e /concluir."
		return s.saveQuickExchange(ctx, text, reply, nil, false), nil
	}

	reply, err := s.ag.HandleWithProgress(ctx, webChatID, text, progress)
	if err != nil {
		return chatResult{}, err
	}
	tasks := s.tasksMentionedInReply(ctx, reply)
	return chatResult{Reply: reply, Tasks: tasks, Mutated: len(tasks) > 0}, nil
}

func (s *Server) saveQuickExchange(ctx context.Context, userText, reply string, tasks []domain.Task, mutated bool) chatResult {
	if err := s.st.SaveMessage(ctx, webChatID, "user", userText); err != nil {
		s.log.Warn("salvar mensagem web", "erro", err)
	}
	if err := s.st.SaveMessage(ctx, webChatID, "assistant", reply); err != nil {
		s.log.Warn("salvar resposta web", "erro", err)
	}
	return chatResult{Reply: reply, Tasks: tasks, Mutated: mutated}
}

func (s *Server) quickToday(ctx context.Context, userText string) (chatResult, error) {
	now := s.now().In(s.loc)
	today := now.Format(domain.DateLayout)

	tasks, err := s.st.ListTasksDueOn(ctx, today)
	if err != nil {
		return chatResult{}, err
	}
	overdue, err := s.st.ListOverdue(ctx, today)
	if err != nil {
		return chatResult{}, err
	}

	all := append(append([]domain.Task{}, overdue...), tasks...)
	var b strings.Builder
	fmt.Fprintf(&b, "📅 %s", formatDateLongBR(now))
	if len(overdue) == 0 && len(tasks) == 0 {
		b.WriteString("\n\nNada agendado para hoje. Aproveite ou crie algo com /nova <título>.")
	} else {
		if len(overdue) > 0 {
			fmt.Fprintf(&b, "\n\n⚠️ %d atrasada(s)", len(overdue))
		}
		if len(tasks) > 0 {
			fmt.Fprintf(&b, "\n🗓 %d para hoje", len(tasks))
		}
		b.WriteString("\n\nVocê pode concluir ou adiar (+1d) direto nos cartões abaixo:")
	}

	if len(all) > 8 {
		all = all[:8]
	}
	return s.saveQuickExchange(ctx, userText, b.String(), all, false), nil
}

func (s *Server) quickGoals(ctx context.Context, userText string) (chatResult, error) {
	goals, err := s.st.ListGoals(ctx, domain.GoalActive, 15)
	if err != nil {
		return chatResult{}, err
	}
	if len(goals) == 0 {
		return s.saveQuickExchange(ctx, userText,
			"🎯 Nenhuma meta ativa ainda.\n\nCrie uma conversando comigo, por exemplo:\n\"quero correr 5 km até o fim do mês\".",
			nil, false), nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "🎯 Metas ativas (%d)", len(goals))
	for _, g := range goals {
		fmt.Fprintf(&b, "\n\n• #%d %s — %d%% (%d/%d tarefas)", g.ID, g.Title, g.ProgressPercent(), g.DoneTasks, g.TotalTasks)
		if g.TargetDate != "" {
			fmt.Fprintf(&b, " · até %s", domain.DateBR(g.TargetDate))
		}
		ms, err := s.st.ListMilestones(ctx, g.ID)
		if err != nil {
			continue
		}
		shown := 0
		for _, m := range ms {
			if m.Status != domain.StatusOpen {
				continue
			}
			if shown == 3 {
				b.WriteString("\n   …")
				break
			}
			line := "\n   – " + m.Title
			if m.DueDate != "" {
				line += " (" + domain.DateBR(m.DueDate) + ")"
			}
			b.WriteString(line)
			shown++
		}
	}
	return s.saveQuickExchange(ctx, userText, b.String(), nil, false), nil
}

func (s *Server) quickNewTask(ctx context.Context, userText, args string) (chatResult, error) {
	title, err := domain.CleanTitle(args)
	if err != nil {
		return s.saveQuickExchange(ctx, userText, "Uso: /nova <título>\nExemplo: /nova comprar pão", nil, false), nil
	}

	id, err := s.st.CreateTask(ctx, domain.Task{
		Title:    title,
		Priority: domain.PriorityMedium,
		Status:   domain.StatusOpen,
	})
	if err != nil {
		return chatResult{}, err
	}

	created, err := s.st.GetTask(ctx, id)
	if err != nil {
		created = domain.Task{ID: id, Title: title, Priority: domain.PriorityMedium, Status: domain.StatusOpen}
	}
	reply := fmt.Sprintf("✅ Tarefa #%d criada: %s\n\nSem prazo por enquanto. Diga o dia e a hora quando quiser.", id, title)
	return s.saveQuickExchange(ctx, userText, reply, []domain.Task{created}, true), nil
}

func (s *Server) quickCompleteTask(ctx context.Context, userText, args string) (chatResult, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(args, "#")), 10, 64)
	if err != nil || id <= 0 {
		return s.saveQuickExchange(ctx, userText, "Uso: /concluir <id>\nVeja os IDs em /hoje.", nil, false), nil
	}

	task, err := s.st.GetTask(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return s.saveQuickExchange(ctx, userText, fmt.Sprintf("Não encontrei a tarefa #%d.", id), nil, false), nil
		}
		return chatResult{}, err
	}
	if task.Status == domain.StatusDone {
		return s.saveQuickExchange(ctx, userText, fmt.Sprintf("A tarefa #%d já estava concluída.", id), nil, false), nil
	}
	if err := s.st.CompleteTask(ctx, id); err != nil {
		return chatResult{}, err
	}
	return s.saveQuickExchange(ctx, userText, fmt.Sprintf("✅ #%d concluída: %s", id, task.Title), nil, true), nil
}

var taskIDMentionRe = regexp.MustCompile(`#(\d+)`)

func (s *Server) tasksMentionedInReply(ctx context.Context, reply string) []domain.Task {
	matches := taskIDMentionRe.FindAllStringSubmatch(reply, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[int64]bool, len(matches))
	var tasks []domain.Task
	for _, m := range matches {
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		t, err := s.st.GetTask(ctx, id)
		if err != nil {
			continue
		}
		tasks = append(tasks, t)
		if len(tasks) == 6 {
			break
		}
	}
	return tasks
}

func (s *Server) renderChatTasks(tasks []domain.Task, session string) string {
	if len(tasks) == 0 {
		return ""
	}
	tpl := s.pages["today"]
	if tpl == nil {
		return ""
	}
	csrf := s.csrfFor(session)
	var b strings.Builder
	for _, t := range tasks {
		if err := tpl.ExecuteTemplate(&b, "task-row", rowData{Task: t, CSRF: csrf, ShowDue: true}); err != nil {
			s.log.Warn("renderizar cartão da conversa", "erro", err)
		}
	}
	return b.String()
}

func chatHelpText() string {
	return `Olá! Eu sou a Orga, seu organizador pessoal de tarefas e metas.

Comandos rápidos:
/hoje — tarefas de hoje e atrasadas
/metas — suas metas ativas
/nova <título> — criar uma tarefa
/concluir <id> — marcar como concluída
/ajuda — esta mensagem

Ou escreva naturalmente, por exemplo:
"marca dentista amanhã às 15h"
"o que tenho essa semana?"
"cria a meta de correr 5 km até dezembro"`
}
