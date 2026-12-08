package agent

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"agente-tarefas/internal/domain"
)

// Response é o contrato JSON que o modelo deve devolver.
type Response struct {
	Reply   string   `json:"reply"`
	Actions []Action `json:"actions"`
}

// Action descreve qualquer mudança pedida pelo modelo. Campos opcionais são
// ponteiros para distinguir "não informado" de "vazio".
type Action struct {
	Type string `json:"type"`

	ID          flexInt64  `json:"id"`
	GoalID      *flexInt64 `json:"goal_id"`
	GoalTitle   string     `json:"goal_title"`
	Title       *string    `json:"title"`
	Notes       *string    `json:"notes"`
	Priority    *string    `json:"priority"`
	DueDate     *string    `json:"due_date"`
	DueTime     *string    `json:"due_time"`
	Remind      *bool      `json:"remind"`
	EstimateMin flexInt    `json:"estimate_min"`
	Description *string    `json:"description"`
	TargetDate  *string    `json:"target_date"`
	Status      *string    `json:"status"`
	Query       string     `json:"query"`
	Date        string     `json:"date"`
}

func (a Action) goalID() int64 {
	if a.GoalID == nil {
		return 0
	}
	return int64(*a.GoalID)
}

// Execute aplica as ações em ordem e devolve as linhas de resultado. Erros de
// uma ação nunca impedem as demais.
func (a *Agent) Execute(ctx context.Context, actions []Action) []string {
	if len(actions) > 16 {
		actions = actions[:16]
	}
	out := make([]string, 0, len(actions))
	for _, act := range actions {
		line, err := a.apply(ctx, act)
		if err != nil {
			a.log.Warn("ação falhou", "tipo", act.Type, "erro", err)
			out = append(out, "⚠️ "+err.Error())
			continue
		}
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func (a *Agent) apply(ctx context.Context, act Action) (string, error) {
	switch strings.ToLower(strings.TrimSpace(act.Type)) {
	case "create_task":
		return a.createTask(ctx, act)
	case "update_task":
		return a.updateTask(ctx, act)
	case "complete_task":
		return a.completeTask(ctx, act)
	case "reschedule_task":
		return a.rescheduleTask(ctx, act)
	case "create_goal":
		return a.createGoal(ctx, act)
	case "update_goal":
		return a.updateGoal(ctx, act)
	case "add_milestone":
		return a.addMilestone(ctx, act)
	case "plan_day":
		return a.planDay(ctx, act)
	case "query_tasks":
		return a.queryTasks(ctx, act)
	default:
		return "", fmt.Errorf("ação desconhecida ignorada: %q", act.Type)
	}
}

func (a *Agent) createTask(ctx context.Context, act Action) (string, error) {
	title, err := domain.CleanTitle(derefStr(act.Title))
	if err != nil {
		return "", fmt.Errorf("não criei a tarefa: %w", err)
	}

	t := domain.Task{
		Title:       title,
		Notes:       clipRunes(derefStr(act.Notes), 2000),
		Priority:    domain.PriorityMedium,
		Status:      domain.StatusOpen,
		EstimateMin: clampInt(int(act.EstimateMin), 0, 1440),
	}
	if act.Priority != nil {
		p, err := domain.ParsePriority(*act.Priority)
		if err != nil {
			return "", fmt.Errorf("não criei %q: %w", title, err)
		}
		t.Priority = p
	}
	if act.DueDate != nil {
		d, err := domain.NormalizeDate(*act.DueDate)
		if err != nil {
			return "", fmt.Errorf("não criei %q: %w", title, err)
		}
		t.DueDate = d
	}
	if act.DueTime != nil {
		tm := strings.TrimSpace(*act.DueTime)
		if !domain.ValidTime(tm) {
			return "", fmt.Errorf("não criei %q: horário inválido %q", title, tm)
		}
		t.DueTime = tm
	}

	var note string
	goalID, goalName, goalErr := a.resolveGoal(ctx, act.goalID(), act.GoalTitle)
	if goalErr != nil {
		// A tarefa continua útil sem meta; apenas avisamos.
		note = " (sem meta: " + goalErr.Error() + ")"
	} else if goalID != nil {
		t.GoalID = goalID
	}

	if t.DueDate != "" && t.DueTime != "" && derefBool(act.Remind, true) {
		remind, err := domain.RemindAt(t.DueDate, t.DueTime, a.loc)
		if err != nil {
			return "", fmt.Errorf("não criei %q: %w", title, err)
		}
		t.RemindAt = remind
	}

	id, err := a.st.CreateTask(ctx, t)
	if err != nil {
		return "", fmt.Errorf("não consegui criar %q: %w", title, err)
	}
	line := fmt.Sprintf("✅ Criada #%d: %s — %s", id, title, dueLabel(t.DueDate, t.DueTime, a.now()))
	if goalName != "" {
		line += " (meta: " + goalName + ")"
	}
	return line + note, nil
}

func (a *Agent) updateTask(ctx context.Context, act Action) (string, error) {
	if act.ID == 0 {
		return "", fmt.Errorf("informe o id da tarefa para atualizar")
	}
	t, err := a.st.GetTask(ctx, int64(act.ID))
	if err != nil {
		return "", fmt.Errorf("tarefa #%d não encontrada", act.ID)
	}

	touchedDue := false
	if act.Title != nil {
		title, err := domain.CleanTitle(*act.Title)
		if err != nil {
			return "", err
		}
		t.Title = title
	}
	if act.Notes != nil {
		t.Notes = clipRunes(strings.TrimSpace(*act.Notes), 2000)
	}
	if act.Priority != nil {
		p, err := domain.ParsePriority(*act.Priority)
		if err != nil {
			return "", err
		}
		t.Priority = p
	}
	if act.DueDate != nil {
		d, err := domain.NormalizeDate(*act.DueDate)
		if err != nil {
			return "", err
		}
		t.DueDate = d
		touchedDue = true
	}
	if act.DueTime != nil {
		tm := strings.TrimSpace(*act.DueTime)
		if !domain.ValidTime(tm) {
			return "", fmt.Errorf("horário inválido: %q", tm)
		}
		t.DueTime = tm
		touchedDue = true
	}
	if act.GoalID != nil {
		if id := act.goalID(); id > 0 {
			g, err := a.st.GetGoal(ctx, id)
			if err != nil {
				return "", fmt.Errorf("meta #%d não encontrada", id)
			}
			t.GoalID = &g.ID
		} else {
			t.GoalID = nil
		}
	} else if strings.TrimSpace(act.GoalTitle) != "" {
		id, _, err := a.resolveGoal(ctx, 0, act.GoalTitle)
		if err != nil {
			return "", err
		}
		t.GoalID = id
	}

	if act.Remind != nil && !*act.Remind {
		t.RemindAt = nil
		t.ReminderSent = false
		touchedDue = true
	}
	if touchedDue && derefBool(act.Remind, true) {
		if t.DueDate != "" && t.DueTime != "" {
			remind, err := domain.RemindAt(t.DueDate, t.DueTime, a.loc)
			if err != nil {
				return "", err
			}
			t.RemindAt = remind
		} else {
			t.RemindAt = nil
		}
		t.ReminderSent = false
	}

	if err := a.st.UpdateTask(ctx, t); err != nil {
		return "", fmt.Errorf("não consegui atualizar a tarefa #%d: %w", t.ID, err)
	}
	return fmt.Sprintf("✏️ Atualizada #%d: %s — %s", t.ID, t.Title, dueLabel(t.DueDate, t.DueTime, a.now())), nil
}

func (a *Agent) completeTask(ctx context.Context, act Action) (string, error) {
	if act.ID == 0 {
		return "", fmt.Errorf("informe o id da tarefa para concluir")
	}
	t, err := a.st.GetTask(ctx, int64(act.ID))
	if err != nil {
		return "", fmt.Errorf("tarefa #%d não encontrada", act.ID)
	}
	if t.Status == domain.StatusDone {
		return fmt.Sprintf("ℹ️ A tarefa #%d já estava concluída: %s", t.ID, t.Title), nil
	}
	if err := a.st.CompleteTask(ctx, t.ID); err != nil {
		return "", fmt.Errorf("não consegui concluir a tarefa #%d: %w", t.ID, err)
	}
	return fmt.Sprintf("✅ Concluída #%d: %s", t.ID, t.Title), nil
}

func (a *Agent) rescheduleTask(ctx context.Context, act Action) (string, error) {
	if act.ID == 0 {
		return "", fmt.Errorf("informe o id da tarefa para reagendar")
	}
	t, err := a.st.GetTask(ctx, int64(act.ID))
	if err != nil {
		return "", fmt.Errorf("tarefa #%d não encontrada", act.ID)
	}
	if act.DueDate == nil {
		return "", fmt.Errorf("informe a nova data da tarefa #%d", t.ID)
	}
	dueDate, err := domain.NormalizeDate(*act.DueDate)
	if err != nil {
		return "", err
	}
	dueTime := t.DueTime
	if act.DueTime != nil {
		dueTime = strings.TrimSpace(*act.DueTime)
		if !domain.ValidTime(dueTime) {
			return "", fmt.Errorf("horário inválido: %q", dueTime)
		}
	}
	var remind *time.Time
	if dueDate != "" && dueTime != "" && derefBool(act.Remind, true) {
		remind, err = domain.RemindAt(dueDate, dueTime, a.loc)
		if err != nil {
			return "", err
		}
	}
	if err := a.st.RescheduleTask(ctx, t.ID, dueDate, dueTime, remind); err != nil {
		return "", fmt.Errorf("não consegui reagendar a tarefa #%d: %w", t.ID, err)
	}
	return fmt.Sprintf("📅 Reagendada #%d: %s — %s", t.ID, t.Title, dueLabel(dueDate, dueTime, a.now())), nil
}

func (a *Agent) createGoal(ctx context.Context, act Action) (string, error) {
	title, err := domain.CleanTitle(derefStr(act.Title))
	if err != nil {
		return "", fmt.Errorf("não criei a meta: %w", err)
	}
	g := domain.Goal{
		Title:       title,
		Description: clipRunes(derefStr(act.Description), 2000),
		Status:      domain.GoalActive,
	}
	if act.TargetDate != nil {
		d, err := domain.NormalizeDate(*act.TargetDate)
		if err != nil {
			return "", fmt.Errorf("não criei a meta %q: %w", title, err)
		}
		g.TargetDate = d
	}
	id, err := a.st.CreateGoal(ctx, g)
	if err != nil {
		return "", fmt.Errorf("não consegui criar a meta %q: %w", title, err)
	}
	line := fmt.Sprintf("🎯 Meta criada #%d: %s", id, title)
	if g.TargetDate != "" {
		line += " (alvo " + domain.DateBR(g.TargetDate) + ")"
	}
	return line, nil
}

func (a *Agent) updateGoal(ctx context.Context, act Action) (string, error) {
	if act.ID == 0 {
		return "", fmt.Errorf("informe o id da meta para atualizar")
	}
	g, err := a.st.GetGoal(ctx, int64(act.ID))
	if err != nil {
		return "", fmt.Errorf("meta #%d não encontrada", act.ID)
	}
	if act.Title != nil {
		title, err := domain.CleanTitle(*act.Title)
		if err != nil {
			return "", err
		}
		g.Title = title
	}
	if act.Description != nil {
		g.Description = clipRunes(strings.TrimSpace(*act.Description), 2000)
	}
	if act.TargetDate != nil {
		d, err := domain.NormalizeDate(*act.TargetDate)
		if err != nil {
			return "", err
		}
		g.TargetDate = d
	}
	if act.Status != nil {
		st, err := domain.ParseGoalStatus(*act.Status)
		if err != nil {
			return "", err
		}
		g.Status = st
	}
	if err := a.st.UpdateGoal(ctx, g); err != nil {
		return "", fmt.Errorf("não consegui atualizar a meta #%d: %w", g.ID, err)
	}
	line := fmt.Sprintf("🎯 Meta atualizada #%d: %s", g.ID, g.Title)
	if g.Status == domain.GoalDone {
		line += " (concluída)"
	}
	return line, nil
}

func (a *Agent) addMilestone(ctx context.Context, act Action) (string, error) {
	goalID, goalName, err := a.resolveGoal(ctx, act.goalID(), act.GoalTitle)
	if err != nil {
		return "", err
	}
	if goalID == nil {
		return "", fmt.Errorf("informe a meta do marco (goal_id ou goal_title)")
	}
	title, err := domain.CleanTitle(derefStr(act.Title))
	if err != nil {
		return "", fmt.Errorf("não adicionei o marco: %w", err)
	}
	m := domain.Milestone{GoalID: *goalID, Title: title, Status: domain.StatusOpen}
	if act.DueDate != nil {
		d, err := domain.NormalizeDate(*act.DueDate)
		if err != nil {
			return "", err
		}
		m.DueDate = d
	}
	if _, err := a.st.CreateMilestone(ctx, m); err != nil {
		return "", fmt.Errorf("não consegui adicionar o marco: %w", err)
	}
	line := fmt.Sprintf("🧭 Marco adicionado em %s: %s", goalName, title)
	if m.DueDate != "" {
		line += " — " + domain.DateBR(m.DueDate)
	}
	return line, nil
}

func (a *Agent) planDay(ctx context.Context, act Action) (string, error) {
	now := a.now()
	date := now.Format(domain.DateLayout)
	if strings.TrimSpace(act.Date) != "" {
		d, err := domain.NormalizeDate(act.Date)
		if err != nil {
			return "", err
		}
		date = d
	}

	var overdue []domain.Task
	if date == now.Format(domain.DateLayout) {
		var err error
		overdue, err = a.st.ListOverdue(ctx, date)
		if err != nil {
			return "", fmt.Errorf("não consegui montar o plano: %w", err)
		}
	}
	due, err := a.st.ListTasksDueOn(ctx, date)
	if err != nil {
		return "", fmt.Errorf("não consegui montar o plano: %w", err)
	}

	day, _ := domain.ParseLocalDate(date, a.loc)
	var b strings.Builder
	fmt.Fprintf(&b, "📋 Plano de %s (%s):", domain.DateBR(date), weekdayPT(day.Weekday()))
	if len(overdue) == 0 && len(due) == 0 {
		b.WriteString("\nNada agendado. Bom momento para adiantar algo ou criar uma tarefa.")
		return b.String(), nil
	}
	if len(overdue) > 0 {
		fmt.Fprintf(&b, "\nAtrasadas (%d):", len(overdue))
		b.WriteString("\n" + taskLines(overdue, now, 20))
	}
	if len(due) > 0 {
		fmt.Fprintf(&b, "\nPara o dia (%d):", len(due))
		b.WriteString("\n" + taskLines(due, now, 20))
	}
	return b.String(), nil
}

func (a *Agent) queryTasks(ctx context.Context, act Action) (string, error) {
	now := a.now()
	today := now.Format(domain.DateLayout)
	query := strings.ToLower(strings.TrimSpace(act.Query))
	if act.Date != "" && query == "" {
		query = "dia"
	}

	switch query {
	case "atrasadas", "atrasada", "overdue":
		tasks, err := a.st.ListOverdue(ctx, today)
		if err != nil {
			return "", fmt.Errorf("não consegui listar as atrasadas: %w", err)
		}
		if len(tasks) == 0 {
			return "✅ Nenhuma tarefa atrasada.", nil
		}
		return fmt.Sprintf("⏰ Atrasadas (%d):\n%s", len(tasks), taskLines(tasks, now, 20)), nil

	case "semana", "próximos", "proximos", "week":
		from := today
		to := now.AddDate(0, 0, 6).Format(domain.DateLayout)
		tasks, err := a.st.ListTasksBetween(ctx, from, to)
		if err != nil {
			return "", fmt.Errorf("não consegui listar a semana: %w", err)
		}
		if len(tasks) == 0 {
			return "Nada agendado para os próximos 7 dias.", nil
		}
		return fmt.Sprintf("🗓️ Próximos 7 dias (%d):\n%s", len(tasks), taskLines(tasks, now, 20)), nil

	case "todas", "tudo", "all":
		tasks, err := a.st.ListOpenTasks(ctx, 50)
		if err != nil {
			return "", fmt.Errorf("não consegui listar as tarefas: %w", err)
		}
		if len(tasks) == 0 {
			return "✅ Nenhuma tarefa aberta.", nil
		}
		return fmt.Sprintf("📌 Tarefas abertas (%d):\n%s", len(tasks), taskLines(tasks, now, 20)), nil

	case "dia", "date":
		date, err := domain.NormalizeDate(act.Date)
		if err != nil || date == "" {
			return "", fmt.Errorf("data inválida: %q", act.Date)
		}
		tasks, err := a.st.ListTasksDueOn(ctx, date)
		if err != nil {
			return "", fmt.Errorf("não consegui listar o dia: %w", err)
		}
		if len(tasks) == 0 {
			return fmt.Sprintf("Nada agendado para %s.", domain.DateBR(date)), nil
		}
		return fmt.Sprintf("📋 %s (%d):\n%s", domain.DateBR(date), len(tasks), taskLines(tasks, now, 20)), nil

	default: // "hoje"
		tasks, err := a.st.ListTasksDueOn(ctx, today)
		if err != nil {
			return "", fmt.Errorf("não consegui listar o dia: %w", err)
		}
		if len(tasks) == 0 {
			return "Nada agendado para hoje.", nil
		}
		return fmt.Sprintf("📋 Hoje (%d):\n%s", len(tasks), taskLines(tasks, now, 20)), nil
	}
}

// resolveGoal encontra uma meta por ID ou por título aproximado.
func (a *Agent) resolveGoal(ctx context.Context, id int64, title string) (*int64, string, error) {
	if id > 0 {
		g, err := a.st.GetGoal(ctx, id)
		if err != nil {
			return nil, "", fmt.Errorf("meta #%d não encontrada", id)
		}
		return &g.ID, g.Title, nil
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, "", nil
	}
	goals, err := a.st.ListGoals(ctx, domain.GoalActive, 0)
	if err != nil {
		return nil, "", fmt.Errorf("não consegui consultar as metas: %w", err)
	}
	needle := strings.ToLower(title)
	for _, g := range goals {
		if strings.ToLower(g.Title) == needle {
			return &g.ID, g.Title, nil
		}
	}
	for _, g := range goals {
		lower := strings.ToLower(g.Title)
		if strings.Contains(lower, needle) || strings.Contains(needle, lower) {
			return &g.ID, g.Title, nil
		}
	}
	return nil, "", fmt.Errorf("meta %q não encontrada", title)
}

// taskLine descreve uma tarefa em uma linha compacta.
func taskLine(t domain.Task, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "• #%d [%s] %s — %s", t.ID, t.Priority.Label(), t.Title, dueLabel(t.DueDate, t.DueTime, now))
	if t.GoalTitle != "" {
		b.WriteString(" (meta: " + t.GoalTitle + ")")
	}
	if t.EstimateMin > 0 {
		fmt.Fprintf(&b, " (%dmin)", t.EstimateMin)
	}
	return b.String()
}

func taskLines(tasks []domain.Task, now time.Time, limit int) string {
	var b strings.Builder
	for i, t := range tasks {
		if i >= limit {
			fmt.Fprintf(&b, "\n… e mais %d", len(tasks)-limit)
			break
		}
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(taskLine(t, now))
	}
	return b.String()
}

// dueLabel combina DueLabel com o horário, quando existir.
func dueLabel(dueDate, dueTime string, now time.Time) string {
	label := domain.DueLabel(dueDate, now)
	if strings.TrimSpace(dueTime) != "" {
		label += " " + dueTime
	}
	return label
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func derefBool(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// usado para depuração e mensagens internas
func actionID(a Action) string {
	return strconv.FormatInt(int64(a.ID), 10)
}
