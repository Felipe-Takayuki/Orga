// Package web serve o dashboard: login por senha, sessão em cookie assinado,
// CSRF e páginas renderizadas no servidor com HTMX.
package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"agente-tarefas/internal/config"
	"agente-tarefas/internal/domain"
	"agente-tarefas/internal/store"
)

//go:embed templates/*.html static/*
var assets embed.FS

const (
	sessionCookie = "orga_sess"
	sessionTTL    = 30 * 24 * time.Hour
)

// Server agrupa store, configuração e templates do dashboard.
type Server struct {
	st      *store.Store
	ag      ChatAgent
	secret  []byte
	pass    []byte
	secure  bool
	loc     *time.Location
	log     *slog.Logger
	now     func() time.Time
	pages   map[string]*template.Template
	handler http.Handler
	// assetVersion vai na query string do CSS para invalidar cache após deploy.
	assetVersion string
}

// rowData alimenta o partial de uma tarefa.
type rowData struct {
	Task    domain.Task
	CSRF    string
	ShowDue bool
}

// emptyData alimenta os estados vazios com microilustração contextual.
type emptyData struct {
	Kind string
	Text string
}

// pageData alimenta o layout completo.
type pageData struct {
	Title    string
	Nav      string
	CSRF     string
	Now      time.Time
	Stats    store.Stats
	Today    []domain.Task
	Overdue  []domain.Task
	Done     []domain.Task
	Goals    []domain.Goal
	Messages []store.Message
	Flash    string
}

// New cria o servidor HTTP do dashboard.
func New(cfg *config.Config, st *store.Store, log *slog.Logger) (*Server, error) {
	if st == nil {
		return nil, fmt.Errorf("web: store é obrigatório")
	}
	if log == nil {
		log = slog.Default()
	}

	s := &Server{
		st:     st,
		secret: []byte(cfg.SessionSecret),
		pass:   []byte(cfg.DashboardPassword),
		secure: cfg.CookieSecure,
		loc:    cfg.Location,
		log:    log,
		now:    time.Now,
	}
	if s.loc == nil {
		s.loc = time.Local
	}
	if err := s.parseTemplates(); err != nil {
		return nil, err
	}
	s.handler = s.routes()
	return s, nil
}

// SetClock injeta um relógio determinístico nos testes.
func (s *Server) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// SetAgent conecta o agente conversacional usado na aba /conversa.
func (s *Server) SetAgent(ag ChatAgent) {
	s.ag = ag
}

// Handler devolve o handler HTTP pronto para o ListenAndServe.
func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) parseTemplates() error {
	ver, err := staticVersion(assets)
	if err != nil {
		return err
	}
	s.assetVersion = ver

	funcs := template.FuncMap{
		"asset":      func(name string) string { return "/static/" + name + "?v=" + s.assetVersion },
		"dateBR":     domain.DateBR,
		"dateLongBR": func(t time.Time) string { return formatDateLongBR(t.In(s.loc)) },
		"clockBR": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.In(s.loc).Format("15:04")
		},
		"dueLabel": func(due string) string { return domain.DueLabel(due, s.now().In(s.loc)) },
		"pct":      func(g domain.Goal) int { return g.ProgressPercent() },
		"empty":    func(kind, text string) emptyData { return emptyData{Kind: kind, Text: text} },
		"timeBR": func(v any) string {
			switch t := v.(type) {
			case time.Time:
				return t.In(s.loc).Format("02/01/2006 15:04")
			case *time.Time:
				if t == nil {
					return ""
				}
				return t.In(s.loc).Format("02/01/2006 15:04")
			}
			return ""
		},
		"row": func(t domain.Task, csrf string, showDue bool) rowData {
			return rowData{Task: t, CSRF: csrf, ShowDue: showDue}
		},
	}

	s.pages = make(map[string]*template.Template, 6)
	for _, name := range []string{"today", "overdue", "goals", "history", "chat", "login"} {
		files := []string{"templates/layout.html", "templates/partials.html", "templates/" + name + ".html"}
		t, err := template.New(name+".html").Funcs(funcs).ParseFS(assets, files...)
		if err != nil {
			return fmt.Errorf("carregar template %s: %w", name, err)
		}
		s.pages[name] = t
	}
	return nil
}

// staticVersion gera um hash curto determinístico sobre todos os estáticos embutidos.
func staticVersion(fsys fs.FS) (string, error) {
	entries, err := fs.ReadDir(fsys, "static")
	if err != nil {
		return "", fmt.Errorf("listar estáticos: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, "static/"+name)
		if err != nil {
			return "", fmt.Errorf("ler %s: %w", name, err)
		}
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write(raw)
	}
	return hex.EncodeToString(h.Sum(nil)[:4]), nil
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()

	sub, err := fs.Sub(assets, "static")
	if err != nil {
		s.log.Error("embutir estáticos", "erro", err)
	} else {
		fsHandler := http.StripPrefix("/static/", http.FileServerFS(sub))
		mux.Handle("GET /static/", cacheStatic(fsHandler))
	}

	mux.HandleFunc("GET /login", s.handleLoginPage)
	mux.HandleFunc("POST /login", s.handleLogin)
	mux.HandleFunc("POST /logout", s.handleLogout)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/hoje", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /hoje", s.handleToday)
	mux.HandleFunc("GET /conversa", s.handleChatPage)
	mux.HandleFunc("POST /conversa/stream", s.handleChatStream)
	mux.HandleFunc("POST /conversa/limpar", s.handleChatClear)
	mux.HandleFunc("GET /atrasadas", s.handleOverdue)
	mux.HandleFunc("GET /metas", s.handleGoals)
	mux.HandleFunc("GET /historico", s.handleHistory)
	mux.HandleFunc("POST /tarefas/{id}/concluir", s.handleComplete)
	mux.HandleFunc("POST /tarefas/{id}/adiar", s.handleSnooze)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	})

	return s.securityHeaders(s.auth(mux))
}

// cacheStatic marca os estáticos como imutáveis: a URL carrega a versão
// (?v=hash), então um deploy novo força o navegador a baixar o arquivo novo.
func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self' https://unpkg.com; style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; font-src 'self' https://fonts.gstatic.com; img-src 'self' data:; connect-src 'self'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/login" || p == "/healthz" || strings.HasPrefix(p, "/static/") {
			next.ServeHTTP(w, r)
			return
		}
		if _, ok := s.session(r); !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// session extrai o cookie de sessão e valida assinatura/expiração.
func (s *Server) session(r *http.Request) (string, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return "", false
	}
	parts := strings.SplitN(c.Value, ".", 2)
	if len(parts) != 2 {
		return "", false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || s.now().Unix() > exp {
		return "", false
	}
	expected := s.signSession(exp)
	if subtle.ConstantTimeCompare([]byte(c.Value), []byte(expected)) != 1 {
		return "", false
	}
	return c.Value, true
}

func (s *Server) signSession(exp int64) string {
	payload := strconv.FormatInt(exp, 10)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte("session|" + payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) csrfFor(session string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte("csrf|" + session))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) checkCSRF(r *http.Request, session string) bool {
	got := r.PostFormValue("csrf")
	if got == "" {
		return false
	}
	return hmac.Equal([]byte(got), []byte(s.csrfFor(session)))
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.session(r); ok {
		http.Redirect(w, r, "/hoje", http.StatusSeeOther)
		return
	}
	s.render(w, "login", pageData{Title: "Entrar", Now: s.now().In(s.loc)})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	got := sha256.Sum256([]byte(r.PostFormValue("senha")))
	want := sha256.Sum256(s.pass)
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		s.log.Warn("tentativa de login inválida", "ip", clientIP(r))
		s.renderStatus(w, "login", pageData{Title: "Entrar", Flash: "Senha incorreta. Tente novamente.", Now: s.now().In(s.loc)}, http.StatusUnauthorized)
		return
	}

	exp := s.now().Add(sessionTTL).Unix()
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    s.signSession(exp),
		Path:     "/",
		Expires:  time.Unix(exp, 0),
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/hoje", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(r)
	if !ok || !s.checkCSRF(r, sess) {
		http.Error(w, "requisição inválida", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) handleToday(w http.ResponseWriter, r *http.Request) {
	sess, _ := s.session(r)
	data := s.baseData(r, sess, "Hoje", "today")
	today := s.now().In(s.loc).Format(domain.DateLayout)
	ctx := r.Context()

	stats, err := s.st.Snapshot(ctx, today, startOfWeek(s.now().In(s.loc)).Format(domain.DateLayout))
	if err != nil {
		s.fail(w, "calcular estatísticas", err)
		return
	}
	data.Stats = stats

	if data.Today, err = s.st.ListTasksDueOn(ctx, today); err != nil {
		s.fail(w, "listar tarefas de hoje", err)
		return
	}
	if data.Overdue, err = s.st.ListOverdue(ctx, today); err != nil {
		s.fail(w, "listar atrasadas", err)
		return
	}
	if data.Goals, err = s.st.ListGoals(ctx, domain.GoalActive, 5); err != nil {
		s.fail(w, "listar metas", err)
		return
	}
	s.render(w, "today", data)
}

func (s *Server) handleOverdue(w http.ResponseWriter, r *http.Request) {
	sess, _ := s.session(r)
	data := s.baseData(r, sess, "Atrasadas", "overdue")
	today := s.now().In(s.loc).Format(domain.DateLayout)

	stats, err := s.st.Snapshot(r.Context(), today, startOfWeek(s.now().In(s.loc)).Format(domain.DateLayout))
	if err != nil {
		s.fail(w, "calcular estatísticas", err)
		return
	}
	data.Stats = stats
	if data.Overdue, err = s.st.ListOverdue(r.Context(), today); err != nil {
		s.fail(w, "listar atrasadas", err)
		return
	}
	s.render(w, "overdue", data)
}

func (s *Server) handleGoals(w http.ResponseWriter, r *http.Request) {
	sess, _ := s.session(r)
	data := s.baseData(r, sess, "Metas", "goals")
	ctx := r.Context()
	now := s.now().In(s.loc)
	today := now.Format(domain.DateLayout)

	stats, err := s.st.Snapshot(ctx, today, startOfWeek(now).Format(domain.DateLayout))
	if err != nil {
		s.fail(w, "calcular estatísticas", err)
		return
	}
	data.Stats = stats

	goals, err := s.st.ListGoals(ctx, domain.GoalActive, 30)
	if err != nil {
		s.fail(w, "listar metas", err)
		return
	}
	for i := range goals {
		ms, err := s.st.ListMilestones(ctx, goals[i].ID)
		if err != nil {
			s.log.Warn("listar marcos", "meta", goals[i].ID, "erro", err)
			continue
		}
		goals[i].Milestones = ms
	}
	data.Goals = goals
	s.render(w, "goals", data)
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	sess, _ := s.session(r)
	data := s.baseData(r, sess, "Histórico", "history")
	now := s.now().In(s.loc)
	today := now.Format(domain.DateLayout)

	stats, err := s.st.Snapshot(r.Context(), today, startOfWeek(now).Format(domain.DateLayout))
	if err != nil {
		s.fail(w, "calcular estatísticas", err)
		return
	}
	data.Stats = stats

	done, err := s.st.DoneTasksSince(r.Context(), now.AddDate(0, 0, -30))
	if err != nil {
		s.fail(w, "listar histórico", err)
		return
	}
	for i, j := 0, len(done)-1; i < j; i, j = i+1, j-1 {
		done[i], done[j] = done[j], done[i]
	}
	data.Done = done
	s.render(w, "history", data)
}

func (s *Server) handleComplete(w http.ResponseWriter, r *http.Request) {
	sess, _ := s.session(r)
	if !s.checkCSRF(r, sess) {
		http.Error(w, "csrf inválido", http.StatusForbidden)
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	task, err := s.st.GetTask(r.Context(), id)
	if err != nil {
		s.taskError(w, "buscar tarefa", err, id)
		return
	}
	if task.Status != domain.StatusDone {
		if err := s.st.CompleteTask(r.Context(), id); err != nil {
			s.taskError(w, "concluir tarefa", err, id)
			return
		}
	}
	updated, err := s.st.GetTask(r.Context(), id)
	if err != nil {
		s.taskError(w, "buscar tarefa concluída", err, id)
		return
	}
	s.respondRow(w, r, updated, sess, true)
}

func (s *Server) handleSnooze(w http.ResponseWriter, r *http.Request) {
	sess, _ := s.session(r)
	if !s.checkCSRF(r, sess) {
		http.Error(w, "csrf inválido", http.StatusForbidden)
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	task, err := s.st.GetTask(r.Context(), id)
	if err != nil {
		s.taskError(w, "buscar tarefa", err, id)
		return
	}
	if task.Status == domain.StatusDone {
		s.respondRow(w, r, task, sess, true)
		return
	}

	days, _ := strconv.Atoi(r.PostFormValue("dias"))
	if days < 1 || days > 30 {
		days = 1
	}
	base := s.now().In(s.loc)
	if task.DueDate != "" {
		if d, err := domain.ParseLocalDate(task.DueDate, s.loc); err == nil && d.After(base) {
			base = d
		}
	}
	newDate := base.AddDate(0, 0, days).Format(domain.DateLayout)
	remindAt, err := domain.RemindAt(newDate, task.DueTime, s.loc)
	if err != nil {
		s.log.Warn("recalcular lembrete", "tarefa", id, "erro", err)
		remindAt = nil
	}
	if err := s.st.RescheduleTask(r.Context(), id, newDate, task.DueTime, remindAt); err != nil {
		s.taskError(w, "adiar tarefa", err, id)
		return
	}
	updated, err := s.st.GetTask(r.Context(), id)
	if err != nil {
		s.taskError(w, "buscar tarefa adiada", err, id)
		return
	}
	s.respondRow(w, r, updated, sess, true)
}

func (s *Server) baseData(r *http.Request, session, title, nav string) pageData {
	return pageData{
		Title: title,
		Nav:   nav,
		CSRF:  s.csrfFor(session),
		Now:   s.now().In(s.loc),
	}
}

func (s *Server) respondRow(w http.ResponseWriter, r *http.Request, t domain.Task, session string, showDue bool) {
	if r.Header.Get("HX-Request") == "" {
		s.redirectBack(w, r)
		return
	}
	tpl := s.pages["today"]
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tpl.ExecuteTemplate(w, "task-row", rowData{Task: t, CSRF: s.csrfFor(session), ShowDue: showDue}); err != nil {
		s.log.Error("renderizar linha de tarefa", "erro", err)
	}
}

func (s *Server) render(w http.ResponseWriter, name string, data pageData) {
	s.renderStatus(w, name, data, http.StatusOK)
}

func (s *Server) renderStatus(w http.ResponseWriter, name string, data pageData, status int) {
	tpl, ok := s.pages[name]
	if !ok {
		http.Error(w, "template desconhecido", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := tpl.ExecuteTemplate(w, "layout", data); err != nil {
		s.log.Error("renderizar página", "template", name, "erro", err)
	}
}

func (s *Server) redirectBack(w http.ResponseWriter, r *http.Request) {
	target := "/hoje"
	if ref := r.Referer(); ref != "" {
		if u, err := url.Parse(ref); err == nil && u.Host == r.Host && strings.HasPrefix(u.Path, "/") {
			target = u.Path
			if u.RawQuery != "" {
				target += "?" + u.RawQuery
			}
		}
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) taskError(w http.ResponseWriter, what string, err error, id int64) {
	s.log.Error(what, "tarefa", id, "erro", err)
	status := http.StatusInternalServerError
	if err == store.ErrNotFound {
		status = http.StatusNotFound
	}
	http.Error(w, "não foi possível processar a tarefa", status)
}

func (s *Server) fail(w http.ResponseWriter, what string, err error) {
	s.log.Error(what, "erro", err)
	http.Error(w, "erro interno", http.StatusInternalServerError)
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("id inválido")
	}
	return id, nil
}

func clientIP(r *http.Request) string {
	host, _, ok := strings.Cut(r.RemoteAddr, ":")
	if !ok {
		return r.RemoteAddr
	}
	return host
}

func startOfWeek(t time.Time) time.Time {
	wd := int(t.Weekday())
	if wd == 0 {
		wd = 7
	}
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	return d.AddDate(0, 0, -(wd - 1))
}

var (
	weekdaysBR = [...]string{"domingo", "segunda", "terça", "quarta", "quinta", "sexta", "sábado"}
	monthsBR   = [...]string{"", "janeiro", "fevereiro", "março", "abril", "maio", "junho", "julho", "agosto", "setembro", "outubro", "novembro", "dezembro"}
)

func formatDateLongBR(t time.Time) string {
	return fmt.Sprintf("%s, %d de %s", weekdaysBR[t.Weekday()], t.Day(), monthsBR[t.Month()])
}
