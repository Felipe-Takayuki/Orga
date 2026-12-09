package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agente-tarefas/internal/domain"
	"agente-tarefas/internal/store"
)

func newTestAgent(t *testing.T, handler http.HandlerFunc) (*Agent, *store.Store, *httptest.Server) {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "test.db"), time.UTC)
	if err != nil {
		t.Fatalf("abrir store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := NewClient("test-key", srv.URL, nil, logger)
	a := New(st, client, time.UTC, logger)
	a.SetClock(func() time.Time {
		return time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	})
	return a, st, srv
}

// chatServer devolve as respostas na ordem informada, uma por chamada.
func chatServer(t *testing.T, replies ...string) http.HandlerFunc {
	t.Helper()
	var calls int
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			writeModels(t, w)
			return
		}
		if r.URL.Path != "/chat/completions" {
			t.Errorf("caminho inesperado: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if calls >= len(replies) {
			t.Errorf("chamadas demais ao chat (%d)", calls)
			calls++
			writeChat(w, "")
			return
		}
		writeChat(w, replies[calls])
		calls++
	}
}

func writeModels(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"data":[
		{"id":"modelo/pago","pricing":{"prompt":"0.000001","completion":"0.000002"}},
		{"id":"modelo/gratis-a","pricing":{"prompt":"0","completion":"0.00"}}
	]}`)
}

func writeChat(w http.ResponseWriter, content string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []map[string]any{
			{"message": map[string]string{"content": content}},
		},
	})
}

func TestIsFree(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		"0": true, "0.0": true, "0.00": true, " 0 ": true,
		"": false, "0.000001": false, "1": false, "abc": false, "-0": true,
	}
	for in, want := range cases {
		if got := isFree(in); got != want {
			t.Errorf("isFree(%q) = %v, queria %v", in, got, want)
		}
	}
}

func TestExtractJSONObject(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"simples", `{"reply":"oi","actions":[]}`, `{"reply":"oi","actions":[]}`},
		{"cerca markdown", "```json\n{\"reply\":\"oi\"}\n```", `{"reply":"oi"}`},
		{"texto antes e depois", `Claro! {"reply":"oi"} que tal?`, `{"reply":"oi"}`},
		{"chaves dentro de string", `{"reply":"use {assim}"}`, `{"reply":"use {assim}"}`},
		{"escape", `{"reply":"aspas \" e \\ }"}`, `{"reply":"aspas \" e \\ }"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := extractJSONObject(tc.in)
			if err != nil {
				t.Fatalf("erro inesperado: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, queria %q", got, tc.want)
			}
		})
	}
}

func TestParseResponseAcceptsFlexibleIDs(t *testing.T) {
	t.Parallel()
	r, err := parseResponse(`{"reply":"ok","actions":[
		{"type":"complete_task","id":"12"},
		{"type":"create_task","title":"X","estimate_min":"30"},
		{"type":"update_task","id":7.0,"goal_id":"3"}
	]}`)
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if len(r.Actions) != 3 {
		t.Fatalf("esperava 3 ações, veio %d", len(r.Actions))
	}
	if r.Actions[0].ID != 12 {
		t.Errorf("id = %d, queria 12", r.Actions[0].ID)
	}
	if r.Actions[1].EstimateMin != 30 {
		t.Errorf("estimate = %d, queria 30", r.Actions[1].EstimateMin)
	}
	if r.Actions[2].ID != 7 || r.Actions[2].goalID() != 3 {
		t.Errorf("id/goal = %d/%d, queria 7/3", r.Actions[2].ID, r.Actions[2].goalID())
	}
}

func TestParseResponseRejectsEmpty(t *testing.T) {
	t.Parallel()
	if _, err := parseResponse(`{"reply":"","actions":[]}`); err == nil {
		t.Fatal("esperava erro para resposta vazia")
	}
	if _, err := parseResponse(`texto sem json`); err == nil {
		t.Fatal("esperava erro sem JSON")
	}
}

func TestHandleCreatesTask(t *testing.T) {
	t.Parallel()
	a, st, _ := newTestAgent(t, chatServer(t,
		`{"reply":"Marquei!","actions":[{"type":"create_task","title":"Ir ao dentista","due_date":"2026-12-09","due_time":"15:00","priority":"alta"}]}`,
	))

	reply, err := a.Handle(context.Background(), 1, "marca dentista amanhã às 15h")
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !strings.Contains(reply, "Marquei!") || !strings.Contains(reply, "Ir ao dentista") {
		t.Fatalf("reply inesperado: %q", reply)
	}

	tasks, err := st.ListOpenTasks(context.Background(), 10)
	if err != nil {
		t.Fatalf("listar: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("esperava 1 tarefa, veio %d", len(tasks))
	}
	got := tasks[0]
	if got.Title != "Ir ao dentista" || got.DueDate != "2026-12-09" || got.DueTime != "15:00" {
		t.Fatalf("tarefa inesperada: %+v", got)
	}
	if got.Priority != domain.PriorityHigh {
		t.Errorf("prioridade = %v, queria alta", got.Priority)
	}
	if got.RemindAt == nil {
		t.Error("esperava lembrete configurado")
	}

	msgs, err := st.RecentMessages(context.Background(), 1, 10)
	if err != nil {
		t.Fatalf("mensagens: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("esperava 2 mensagens (user+assistant), veio %d", len(msgs))
	}
	if msgs[1].Role != "assistant" {
		t.Errorf("última mensagem = %q, queria assistant", msgs[1].Role)
	}
}

func TestHandleCreatesTaskWhenModelAsksDueDate(t *testing.T) {
	t.Parallel()
	a, st, _ := newTestAgent(t, chatServer(t,
		`{"reply":"Para qual dia e horário você quer a tarefa de Kumon?","actions":[]}`,
		`{"reply":"Qual horário fica melhor?","actions":[]}`,
	))

	reply, err := a.Handle(context.Background(), 1, "fazer tarefa kumon hoje")
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if strings.Contains(reply, "horário") {
		t.Fatalf("bot insistiu no horário: %q", reply)
	}
	if !strings.Contains(reply, "Kumon") {
		t.Fatalf("reply inesperado: %q", reply)
	}

	tasks, err := st.ListOpenTasks(context.Background(), 10)
	if err != nil {
		t.Fatalf("listar: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("esperava 1 tarefa, veio %d", len(tasks))
	}
	if got := tasks[0]; got.Title != "Kumon" || got.DueDate != "2026-12-08" || got.DueTime != "" {
		t.Fatalf("tarefa inesperada: %+v", got)
	}
}

func TestHandleRetriesCreateAfterClarify(t *testing.T) {
	t.Parallel()
	a, st, _ := newTestAgent(t, chatServer(t,
		`{"reply":"Que dia e horário?","actions":[]}`,
		`{"reply":"Criei a tarefa de Kumon para hoje.","actions":[{"type":"create_task","title":"Fazer tarefa Kumon","due_date":"2026-12-08"}]}`,
	))

	reply, err := a.Handle(context.Background(), 1, "fazer tarefa kumon hoje")
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !strings.Contains(reply, "Criei a tarefa de Kumon") {
		t.Fatalf("reply inesperado: %q", reply)
	}

	tasks, err := st.ListOpenTasks(context.Background(), 10)
	if err != nil {
		t.Fatalf("listar: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("esperava 1 tarefa, veio %d", len(tasks))
	}
	if got := tasks[0]; got.Title != "Fazer tarefa Kumon" || got.DueDate != "2026-12-08" {
		t.Fatalf("tarefa inesperada: %+v", got)
	}
}

func TestHandleRepairsMalformedJSON(t *testing.T) {
	t.Parallel()
	a, st, _ := newTestAgent(t, chatServer(t,
		"Desculpe, aqui está: {reply: errado}",
		`{"reply":"Criei.","actions":[{"type":"create_task","title":"Comprar pão"}]}`,
	))

	reply, err := a.Handle(context.Background(), 1, "cria tarefa comprar pão")
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !strings.Contains(reply, "Criei.") {
		t.Fatalf("reply inesperado: %q", reply)
	}
	tasks, _ := st.ListOpenTasks(context.Background(), 10)
	if len(tasks) != 1 || tasks[0].Title != "Comprar pão" {
		t.Fatalf("tarefa não criada após reparo: %+v", tasks)
	}
}

func TestHandleInvalidActionKeepsReply(t *testing.T) {
	t.Parallel()
	a, _, _ := newTestAgent(t, chatServer(t,
		`{"reply":"Vou ver.","actions":[{"type":"explodir"},{"type":"complete_task","id":999}]}`,
	))

	reply, err := a.Handle(context.Background(), 1, "oi")
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !strings.Contains(reply, "Vou ver.") {
		t.Fatalf("reply perdido: %q", reply)
	}
	if !strings.Contains(reply, "desconhecida") || !strings.Contains(reply, "não encontrada") {
		t.Fatalf("esperava avisos das ações inválidas: %q", reply)
	}
}

func TestHandleQueryToday(t *testing.T) {
	t.Parallel()
	a, st, _ := newTestAgent(t, chatServer(t,
		`{"reply":"Seu dia:","actions":[{"type":"query_tasks","query":"hoje"}]}`,
	))

	if _, err := st.CreateTask(context.Background(), domain.Task{
		Title:    "Reunião",
		Priority: domain.PriorityHigh,
		Status:   domain.StatusOpen,
		DueDate:  "2026-12-08",
		DueTime:  "09:00",
	}); err != nil {
		t.Fatalf("criar: %v", err)
	}

	reply, err := a.Handle(context.Background(), 1, "o que tenho hoje?")
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !strings.Contains(reply, "Seu dia:") || !strings.Contains(reply, "Reunião") {
		t.Fatalf("reply inesperado: %q", reply)
	}
}

func TestHandleLLMFailureReturnsFriendlyError(t *testing.T) {
	t.Parallel()
	a, _, _ := newTestAgent(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			writeModels(t, w)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"message":"cota"}}`)
	})

	reply, err := a.Handle(context.Background(), 1, "oi")
	if err != nil {
		t.Fatalf("Handle não deveria falhar: %v", err)
	}
	if !strings.Contains(reply, "⚠️") {
		t.Fatalf("esperava aviso amigável: %q", reply)
	}
}

func TestExecutePlanDay(t *testing.T) {
	t.Parallel()
	a, st, _ := newTestAgent(t, chatServer(t))
	if _, err := st.CreateTask(context.Background(), domain.Task{
		Title:   "Pagar conta",
		Status:  domain.StatusOpen,
		DueDate: "2026-12-08",
	}); err != nil {
		t.Fatalf("criar: %v", err)
	}

	lines := a.Execute(context.Background(), []Action{{Type: "plan_day"}})
	if len(lines) != 1 || !strings.Contains(lines[0], "Pagar conta") {
		t.Fatalf("plano inesperado: %#v", lines)
	}
}

func TestModelsOverrideSkipsDiscovery(t *testing.T) {
	t.Parallel()
	var called bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			called = true
		}
		writeChat(w, `{"reply":"ok","actions":[]}`)
	}))
	defer srv.Close()

	c := NewClient("k", srv.URL, []string{"meu/modelo"}, nil)
	if _, err := c.Chat(context.Background(), []ChatMessage{{Role: "user", Content: "oi"}}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if called {
		t.Fatal("não deveria consultar /models quando há override")
	}
}

func TestSanitizeReply(t *testing.T) {
	t.Parallel()
	in := "```json\n{\"reply\":\"oi\"}\n```"
	out := sanitizeReply(in)
	if strings.Contains(out, "```") || strings.HasPrefix(out, "{") {
		t.Fatalf("sanitize ineficaz: %q", out)
	}
	long := strings.Repeat("á", 2000)
	if n := len([]rune(sanitizeReply(long))); n > 1201 {
		t.Fatalf("não limitou o tamanho: %d", n)
	}
}

func TestHandleWithProgressEmitsStages(t *testing.T) {
	t.Parallel()
	a, _, _ := newTestAgent(t, chatServer(t,
		`{"reply":"Anotei!","actions":[{"type":"create_task","title":"Comprar café"}]}`,
	))

	var stages []string
	reply, err := a.HandleWithProgress(context.Background(), -1, "anota comprar café", func(stage, label string) {
		if label == "" {
			t.Errorf("label vazio no estágio %q", stage)
		}
		stages = append(stages, stage)
	})
	if err != nil {
		t.Fatalf("HandleWithProgress: %v", err)
	}
	if !strings.Contains(reply, "Comprar café") {
		t.Fatalf("resposta inesperada: %q", reply)
	}
	got := strings.Join(stages, ",")
	if got != "reading,thinking,acting" {
		t.Fatalf("estágios = %q, queria %q", got, "reading,thinking,acting")
	}
}

func TestSanitizeReplyNeverLeaksJSON(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "json truncado com acoes do usuario",
			in:   `{"reply": "Criei 3 treinos físicos para a semana: hoje, sexta e segunda. Junto com os treinos de Taiko, você tem uma boa frequência.", "actions": [{"type": "create_task", "title": "Treino físico", "due_date": "2026-12-08", "priority": "média"}, {"type": "create_task", "title": "Treino físico", "due_date": "2026-12-11", `,
			want: "",
		},
		{
			name: "json truncado sem acoes resgata reply natural",
			in:   `{"reply": "Oi! Tudo certo por aqui, vamos organizar sua semana.", "actions": [`,
			want: "Oi! Tudo certo por aqui, vamos organizar sua semana.",
		},
		{
			name: "cerca markdown nao fechada com json truncado",
			in:   "```json\n{\"reply\":\"Oi\",\"actions\":[{\"type\":\"create_task\"",
			want: "",
		},
		{
			name: "texto antes de json quebrado com acoes",
			in:   `Claro! {"reply": "Feito", "actions": [{"type": "create_task"`,
			want: "",
		},
		{
			name: "linguagem natural pura",
			in:   "Oi! Como posso ajudar com suas tarefas hoje?",
			want: "Oi! Como posso ajudar com suas tarefas hoje?",
		},
		{
			name: "linguagem natural com colchetes",
			in:   "[1/3] Treino físico anotado para hoje!",
			want: "[1/3] Treino físico anotado para hoje!",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sanitizeReply(tc.in)
			if got != tc.want {
				t.Fatalf("sanitizeReply() = %q, queria %q", got, tc.want)
			}
		})
	}
}

func TestHandleTruncatedJSONReturnsNaturalLanguage(t *testing.T) {
	t.Parallel()
	truncated := `{"reply": "Criei 3 treinos físicos para a semana: hoje, sexta e segunda.", "actions": [{"type": "create_task", "title": "Treino físico", "due_date": "2026-12-08", "priority": "média"}, {"type": "create_task", "title": "Treino físico", "due_date": "2026-12-11", `
	a, st, _ := newTestAgent(t, chatServer(t, truncated, truncated))

	reply, err := a.Handle(context.Background(), 1, "marca 3 treinos físicos na semana")
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if strings.Contains(reply, "{") || strings.Contains(reply, `"reply"`) || strings.Contains(reply, `"actions"`) {
		t.Fatalf("vazou JSON na resposta ao usuário: %q", reply)
	}
	if !strings.Contains(reply, "⚠️") {
		t.Fatalf("esperava aviso amigável em linguagem natural, veio: %q", reply)
	}

	tasks, err := st.ListOpenTasks(context.Background(), 10)
	if err != nil {
		t.Fatalf("listar: %v", err)
	}
	if len(tasks) != 0 {
		t.Fatalf("não deveria criar tarefas parciais de JSON truncado, criou %d", len(tasks))
	}

	msgs, err := st.RecentMessages(context.Background(), 1, 10)
	if err != nil {
		t.Fatalf("mensagens: %v", err)
	}
	if len(msgs) != 2 || strings.Contains(msgs[1].Content, `"reply"`) {
		t.Fatalf("histórico salvou JSON bruto: %+v", msgs)
	}
}

func TestHandlePlainTextFallbackReturnsNaturalLanguage(t *testing.T) {
	t.Parallel()
	plain := "Tudo ótimo! Se quiser, posso te ajudar a organizar seus treinos da semana."
	a, _, _ := newTestAgent(t, chatServer(t, plain, plain))

	reply, err := a.Handle(context.Background(), 1, "oi, tudo bem?")
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if reply != plain {
		t.Fatalf("reply = %q, queria %q", reply, plain)
	}
}

func TestBuildContextSkipsBrokenJSONInHistory(t *testing.T) {
	t.Parallel()
	a, _, _ := newTestAgent(t, chatServer(t))
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	history := []store.Message{
		{Role: "user", Content: "oi"},
		{Role: "assistant", Content: `{"reply": "Criei 3 treinos", "actions": [{"type": "create_task"`},
	}

	ctxText := a.buildContext(context.Background(), now, history, "continuando")
	if strings.Contains(ctxText, `"actions"`) || strings.Contains(ctxText, `"reply"`) {
		t.Fatalf("buildContext vazou JSON quebrado do histórico: %s", ctxText)
	}
}
