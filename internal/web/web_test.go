package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"agente-tarefas/internal/agent"
	"agente-tarefas/internal/config"
	"agente-tarefas/internal/domain"
	"agente-tarefas/internal/store"
)

var testLoc = mustLoc("America/Sao_Paulo")

func mustLoc(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

const testPassword = "senha-de-teste"

func newTestServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "web.db"), testLoc)
	if err != nil {
		t.Fatalf("abrir banco: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("migrar: %v", err)
	}

	cfg := &config.Config{
		DashboardPassword: testPassword,
		SessionSecret:     "segredo-de-teste-bem-longo-para-hmac",
		Location:          testLoc,
		CookieSecure:      false,
	}
	s, err := New(cfg, st, nil)
	if err != nil {
		t.Fatalf("criar servidor: %v", err)
	}
	s.SetClock(func() time.Time { return time.Date(2026, 12, 8, 9, 0, 0, 0, testLoc) })
	return s, st
}

func doLogin(t *testing.T, s *Server, senha string) (*httptest.ResponseRecorder, *http.Cookie) {
	t.Helper()
	form := url.Values{"senha": {senha}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)

	var c *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == sessionCookie {
			c = ck
		}
	}
	return rec, c
}

func authedGet(t *testing.T, s *Server, cookie *http.Cookie, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([0-9a-f]+)"`)

func csrfFrom(t *testing.T, body string) string {
	t.Helper()
	m := csrfRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("csrf não encontrado no HTML:\n%s", truncate(body, 400))
	}
	return m[1]
}

func TestLoginRejectsWrongPassword(t *testing.T) {
	s, _ := newTestServer(t)
	rec, c := doLogin(t, s, "errada")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, quer 401", rec.Code)
	}
	if c != nil && c.Value != "" {
		t.Error("não deveria emitir cookie de sessão")
	}
	if !strings.Contains(rec.Body.String(), "Senha incorreta") {
		t.Errorf("esperava mensagem de erro no HTML:\n%s", truncate(rec.Body.String(), 400))
	}
}

func TestLoginRedirectsAndServesToday(t *testing.T) {
	s, st := newTestServer(t)
	ctx := context.Background()
	if _, err := st.CreateTask(ctx, domain.Task{Title: "escrever proposta", DueDate: "2026-12-08"}); err != nil {
		t.Fatal(err)
	}

	rec, c := doLogin(t, s, testPassword)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status do login = %d, quer 303", rec.Code)
	}
	if c == nil || c.Value == "" {
		t.Fatal("cookie de sessão não emitido")
	}
	if !c.HttpOnly {
		t.Error("cookie deveria ser HttpOnly")
	}

	page := authedGet(t, s, c, "/hoje")
	if page.Code != http.StatusOK {
		t.Fatalf("status /hoje = %d, quer 200:\n%s", page.Code, truncate(page.Body.String(), 400))
	}
	body := page.Body.String()
	for _, want := range []string{"Para hoje", "escrever proposta", "para hoje"} {
		if !strings.Contains(body, want) {
			t.Errorf("página sem %q", want)
		}
	}
}

func TestProtectedPagesRedirectToLogin(t *testing.T) {
	s, _ := newTestServer(t)
	for _, path := range []string{"/hoje", "/conversa", "/atrasadas", "/metas", "/historico", "/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Errorf("%s: status = %d, quer 303", path, rec.Code)
			continue
		}
		if loc := rec.Header().Get("Location"); loc != "/login" {
			t.Errorf("%s: Location = %q, quer /login", path, loc)
		}
	}
}

func TestTamperedCookieIsRejected(t *testing.T) {
	s, _ := newTestServer(t)
	_, c := doLogin(t, s, testPassword)
	if c == nil {
		t.Fatal("sem cookie")
	}
	bad := &http.Cookie{Name: sessionCookie, Value: c.Value + "00"}
	rec := authedGet(t, s, bad, "/hoje")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status com cookie adulterado = %d, quer 303", rec.Code)
	}
}

func TestCompleteTaskRequiresCSRFAndUpdatesRow(t *testing.T) {
	s, st := newTestServer(t)
	ctx := context.Background()
	id, err := st.CreateTask(ctx, domain.Task{Title: "pagar aluguel", DueDate: "2026-12-08"})
	if err != nil {
		t.Fatal(err)
	}

	_, c := doLogin(t, s, testPassword)
	page := authedGet(t, s, c, "/hoje")
	csrf := csrfFrom(t, page.Body.String())

	// Sem token: 403.
	req := httptest.NewRequest(http.MethodPost, "/tarefas/"+itoa(id)+"/concluir", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("sem csrf: status = %d, quer 403", rec.Code)
	}

	// Com token e cabeçalho HTMX: devolve a linha atualizada.
	form := url.Values{"csrf": {csrf}}
	req = httptest.NewRequest(http.MethodPost, "/tarefas/"+itoa(id)+"/concluir", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(c)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("concluir: status = %d, quer 200:\n%s", rec.Code, truncate(rec.Body.String(), 400))
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="task-`+itoa(id)+`"`) || !strings.Contains(body, "is-done") {
		t.Errorf("linha devolvida não parece concluída:\n%s", body)
	}

	task, err := st.GetTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != domain.StatusDone {
		t.Errorf("status da tarefa = %q, quer done", task.Status)
	}
}

func TestSnoozeMovesTaskForward(t *testing.T) {
	s, st := newTestServer(t)
	ctx := context.Background()
	id, err := st.CreateTask(ctx, domain.Task{Title: "revisar texto", DueDate: "2026-12-08"})
	if err != nil {
		t.Fatal(err)
	}

	_, c := doLogin(t, s, testPassword)
	csrf := csrfFrom(t, authedGet(t, s, c, "/hoje").Body.String())

	form := url.Values{"csrf": {csrf}, "dias": {"2"}}
	req := httptest.NewRequest(http.MethodPost, "/tarefas/"+itoa(id)+"/adiar", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("adiar: status = %d, quer 200:\n%s", rec.Code, truncate(rec.Body.String(), 400))
	}

	task, err := st.GetTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if task.DueDate != "2026-12-10" {
		t.Errorf("due_date = %q, quer 2026-12-10", task.DueDate)
	}
}

func TestSnoozeButtonIsStyledAndCacheBusted(t *testing.T) {
	s, st := newTestServer(t)
	ctx := context.Background()
	if _, err := st.CreateTask(ctx, domain.Task{Title: "revisar texto", DueDate: "2026-12-08"}); err != nil {
		t.Fatal(err)
	}

	_, c := doLogin(t, s, testPassword)
	page := authedGet(t, s, c, "/hoje").Body.String()
	if !strings.Contains(page, `class="snooze-btn"`) {
		t.Errorf("botão +1d sem a classe snooze-btn:\n%s", truncate(page, 600))
	}
	want := "app.css?v=" + s.assetVersion
	if !strings.Contains(page, want) {
		t.Errorf("link do CSS sem versão %q:\n%s", want, truncate(page, 600))
	}

	req := httptest.NewRequest(http.MethodGet, "/static/app.css?v="+s.assetVersion, nil)
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET app.css: status = %d, quer 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("Cache-Control = %q, quer immutable", cc)
	}
	if css := rec.Body.String(); !strings.Contains(css, "button.snooze-btn") {
		t.Error("app.css não estiliza button.snooze-btn")
	}
}

func TestGoalsPageRendersProgress(t *testing.T) {
	s, st := newTestServer(t)
	ctx := context.Background()
	goal, err := st.CreateGoal(ctx, domain.Goal{Title: "lançar MVP", TargetDate: "2026-12-31"})
	if err != nil {
		t.Fatal(err)
	}
	doneID, err := st.CreateTask(ctx, domain.Task{Title: "escrever README", GoalID: &goal})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteTask(ctx, doneID); err != nil {
		t.Fatal(err)
	}

	_, c := doLogin(t, s, testPassword)
	rec := authedGet(t, s, c, "/metas")
	if rec.Code != http.StatusOK {
		t.Fatalf("status /metas = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"lançar MVP", "100%", "1/1 tarefas", `<span class="n">1</span><span class="l">metas ativas</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("página de metas sem %q:\n%s", want, truncate(body, 600))
		}
	}
}

func TestBrandAssetsAndThemeScriptAreServed(t *testing.T) {
	s, _ := newTestServer(t)

	// Página de login (pública) deve trazer a logo, alternador de tema e estáticos versionados.
	loginReq := httptest.NewRequest(http.MethodGet, "/login", nil)
	loginRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("GET /login = %d, quer 200", loginRec.Code)
	}
	loginBody := loginRec.Body.String()
	for _, want := range []string{
		"brand-mark--lg",
		"data-theme-toggle",
		"favicon.svg?v=" + s.assetVersion,
		"theme.js?v=" + s.assetVersion,
		"app.css?v=" + s.assetVersion,
	} {
		if !strings.Contains(loginBody, want) {
			t.Errorf("/login sem %q", want)
		}
	}

	// Página autenticada exibe a marca e a data editorial por extenso.
	_, c := doLogin(t, s, testPassword)
	todayBody := authedGet(t, s, c, "/hoje").Body.String()
	for _, want := range []string{"brand-mark", "terça, 8 de dezembro", "data-theme-toggle"} {
		if !strings.Contains(todayBody, want) {
			t.Errorf("/hoje sem %q", want)
		}
	}

	// Favicon SVG e theme.js servidos com Cache-Control imutável.
	for _, tc := range []struct {
		path string
		mime string
		body string
	}{
		{"/static/favicon.svg?v=" + s.assetVersion, "image/svg+xml", "<svg"},
		{"/static/theme.js?v=" + s.assetVersion, "javascript", "orga-theme"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, quer 200", tc.path, rec.Code)
		}
		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Errorf("%s Cache-Control = %q, quer immutable", tc.path, cc)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, tc.mime) {
			t.Errorf("%s Content-Type = %q, quer conter %q", tc.path, ct, tc.mime)
		}
		if !strings.Contains(rec.Body.String(), tc.body) {
			t.Errorf("%s sem %q", tc.path, tc.body)
		}
	}
}

func TestCSPAllowsGoogleFontsWithoutInlineScripts(t *testing.T) {
	s, _ := newTestServer(t)
	_, c := doLogin(t, s, testPassword)
	csp := authedGet(t, s, c, "/hoje").Header().Get("Content-Security-Policy")
	for _, want := range []string{
		"default-src 'self'",
		"https://fonts.googleapis.com",
		"font-src 'self' https://fonts.gstatic.com",
	} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP sem %q: %s", want, csp)
		}
	}
	scriptPart, _, _ := strings.Cut(csp, "; style-src")
	if strings.Contains(scriptPart, "unsafe-inline") {
		t.Errorf("script-src não deve permitir unsafe-inline: %s", csp)
	}
}

func TestDefaultsAreSafe(t *testing.T) {
	// Toda página protegida deve ter nosniff e CSP.
	s, _ := newTestServer(t)
	rec, c := doLogin(t, s, testPassword)
	page := authedGet(t, s, c, "/hoje")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login status = %d", rec.Code)
	}
	h := page.Header()
	if h.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("faltou X-Content-Type-Options")
	}
	if !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'self'") {
		t.Error("faltou CSP")
	}
}

type stubChatAgent struct {
	fn func(ctx context.Context, chatID int64, text string, progress agent.ProgressFunc) (string, error)
}

func (a stubChatAgent) HandleWithProgress(ctx context.Context, chatID int64, text string, progress agent.ProgressFunc) (string, error) {
	return a.fn(ctx, chatID, text, progress)
}

func postChatSSE(t *testing.T, s *Server, c *http.Cookie, csrf, msg string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{"csrf": {csrf}, "mensagem": {msg}}
	req := httptest.NewRequest(http.MethodPost, "/conversa/stream", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "text/event-stream")
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestChatPageRequiresAuthAndRenders(t *testing.T) {
	s, st := newTestServer(t)
	ctx := context.Background()
	// Mensagem de outro chat (Telegram) não pode vazar para /conversa.
	if err := st.SaveMessage(ctx, 99999, "user", "segredo do telegram"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveMessage(ctx, webChatID, "user", "olá orga web"); err != nil {
		t.Fatal(err)
	}

	_, c := doLogin(t, s, testPassword)
	rec := authedGet(t, s, c, "/conversa")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /conversa = %d, quer 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`id="chat-form"`, "chat.js?v=" + s.assetVersion, "olá orga web", `href="/conversa"`} {
		if !strings.Contains(body, want) {
			t.Errorf("/conversa sem %q", want)
		}
	}
	if strings.Contains(body, "segredo do telegram") {
		t.Error("/conversa vazou histórico do Telegram")
	}

	// chat.js servido com Cache-Control imutável.
	jsReq := httptest.NewRequest(http.MethodGet, "/static/chat.js?v="+s.assetVersion, nil)
	jsRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(jsRec, jsReq)
	if jsRec.Code != http.StatusOK {
		t.Fatalf("GET chat.js = %d, quer 200", jsRec.Code)
	}
	if cc := jsRec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("chat.js Cache-Control = %q, quer immutable", cc)
	}
}

func TestChatStreamQuickCommands(t *testing.T) {
	s, st := newTestServer(t)
	ctx := context.Background()
	_, c := doLogin(t, s, testPassword)
	csrf := csrfFrom(t, authedGet(t, s, c, "/conversa").Body.String())

	// Sem CSRF: 403.
	form := url.Values{"mensagem": {"/hoje"}}
	noCSRF := httptest.NewRequest(http.MethodPost, "/conversa/stream", strings.NewReader(form.Encode()))
	noCSRF.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noCSRF.AddCookie(c)
	noCSRFRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(noCSRFRec, noCSRF)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("sem csrf: status = %d, quer 403", noCSRFRec.Code)
	}

	// /nova cria tarefa e devolve cartão HTMX.
	rec := postChatSSE(t, s, c, csrf, "/nova comprar café")
	if rec.Code != http.StatusOK {
		t.Fatalf("/nova status = %d, quer 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, quer text/event-stream", ct)
	}
	sseBody := rec.Body.String()
	for _, want := range []string{"event: status", "event: done", "comprar café", "snooze-btn", "/tarefas/1/concluir"} {
		if !strings.Contains(sseBody, want) {
			t.Errorf("SSE /nova sem %q:\n%s", want, sseBody)
		}
	}

	// /concluir 1 marca a tarefa como concluída.
	doneRec := postChatSSE(t, s, c, csrf, "/concluir 1")
	if doneRec.Code != http.StatusOK || !strings.Contains(doneRec.Body.String(), "concluída") {
		t.Fatalf("/concluir falhou: %d\n%s", doneRec.Code, doneRec.Body.String())
	}
	gotTask, err := st.GetTask(ctx, 1)
	if err != nil || gotTask.Status != domain.StatusDone {
		t.Fatalf("tarefa #1 status = %q, err = %v", gotTask.Status, err)
	}

	// /hoje, /metas e /ajuda respondem via SSE sem chamar LLM.
	for _, cmd := range []string{"/hoje", "/metas", "/ajuda"} {
		r := postChatSSE(t, s, c, csrf, cmd)
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "event: done") {
			t.Errorf("%s não concluiu SSE: %d\n%s", cmd, r.Code, r.Body.String())
		}
	}
}

func TestChatStreamWithAgentProgress(t *testing.T) {
	s, st := newTestServer(t)
	ctx := context.Background()
	id, err := st.CreateTask(ctx, domain.Task{Title: "revisar plano", DueDate: "2026-12-08"})
	if err != nil {
		t.Fatal(err)
	}

	s.SetAgent(stubChatAgent{fn: func(_ context.Context, chatID int64, text string, progress agent.ProgressFunc) (string, error) {
		if chatID != webChatID {
			t.Errorf("chatID = %d, quer %d", chatID, webChatID)
		}
		progress("reading", "Lendo suas tarefas e metas…")
		progress("thinking", "Pensando na melhor resposta…")
		progress("acting", "Aplicando mudanças na agenda…")
		return "Pronto!\n\n✅ Tarefa #" + itoa(id) + " atualizada: revisar plano", nil
	}})

	_, c := doLogin(t, s, testPassword)
	csrf := csrfFrom(t, authedGet(t, s, c, "/conversa").Body.String())

	rec := postChatSSE(t, s, c, csrf, "atualiza minha tarefa")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, quer 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Lendo suas tarefas e metas",
		"Pensando na melhor resposta",
		"Aplicando mudanças na agenda",
		"event: done",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("SSE agente sem %q:\n%s", want, body)
		}
	}

	// Extrai o JSON de event: done e confere o cartão da tarefa #id.
	idx := strings.LastIndex(body, "event: done\ndata: ")
	if idx < 0 {
		t.Fatalf("event: done ausente:\n%s", body)
	}
	rawJSON := strings.TrimSpace(body[idx+len("event: done\ndata: "):])
	var payload sseDonePayload
	if err := json.Unmarshal([]byte(rawJSON), &payload); err != nil {
		t.Fatalf("JSON inválido em done: %v\n%s", err, rawJSON)
	}
	if !strings.Contains(payload.TasksHTML, `id="task-`+itoa(id)+`"`) {
		t.Errorf("tasks_html sem cartão da tarefa #%d:\n%s", id, payload.TasksHTML)
	}
}

func TestChatClearOnlyRemovesWebHistory(t *testing.T) {
	s, st := newTestServer(t)
	ctx := context.Background()
	if err := st.SaveMessage(ctx, 12345, "user", "mensagem telegram"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveMessage(ctx, webChatID, "user", "mensagem web"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(ctx, domain.Task{Title: "manter tarefa", DueDate: "2026-12-08"}); err != nil {
		t.Fatal(err)
	}

	_, c := doLogin(t, s, testPassword)
	csrf := csrfFrom(t, authedGet(t, s, c, "/conversa").Body.String())

	form := url.Values{"csrf": {csrf}}
	req := httptest.NewRequest(http.MethodPost, "/conversa/limpar", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("limpar status = %d, quer 303", rec.Code)
	}

	webMsgs, _ := st.RecentMessages(ctx, webChatID, 10)
	if len(webMsgs) != 0 {
		t.Errorf("histórico web não foi limpo: %d", len(webMsgs))
	}
	tgMsgs, _ := st.RecentMessages(ctx, 12345, 10)
	if len(tgMsgs) != 1 {
		t.Errorf("histórico do Telegram foi afetado: %d", len(tgMsgs))
	}
	tasks, _ := st.ListOpenTasks(ctx, 10)
	if len(tasks) != 1 {
		t.Errorf("tarefas foram afetadas: %d", len(tasks))
	}
}

func itoa(v int64) string {
	return strconv.FormatInt(v, 10)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
