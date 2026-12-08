package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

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
	for _, path := range []string{"/hoje", "/atrasadas", "/metas", "/historico", "/"} {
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
	for _, want := range []string{"lançar MVP", "100%", "1/1 tarefas"} {
		if !strings.Contains(body, want) {
			t.Errorf("página de metas sem %q:\n%s", want, truncate(body, 600))
		}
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

func itoa(v int64) string {
	return strconv.FormatInt(v, 10)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
