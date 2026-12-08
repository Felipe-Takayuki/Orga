// Package planner monta as mensagens recorrentes (plano diário, check-in da
// noite e revisão semanal) sem gastar cota de LLM.
package planner

import (
	"context"
	"fmt"
	"strings"
	"time"

	"agente-tarefas/internal/domain"
	"agente-tarefas/internal/store"
)

const maxLines = 8

// Planner lê o estado atual e transforma em texto para o usuário.
type Planner struct {
	st  *store.Store
	loc *time.Location
	now func() time.Time
}

// New cria o planner. loc nulo vira time.Local.
func New(st *store.Store, loc *time.Location) *Planner {
	if loc == nil {
		loc = time.Local
	}
	return &Planner{st: st, loc: loc, now: time.Now}
}

// SetClock injeta um relógio determinístico nos testes.
func (p *Planner) SetClock(now func() time.Time) {
	if now != nil {
		p.now = now
	}
}

// Morning monta o plano do dia: atrasadas, tarefas de hoje e metas ativas.
func (p *Planner) Morning(ctx context.Context) (string, error) {
	now := p.now().In(p.loc)
	today := now.Format(domain.DateLayout)

	todayTasks, err := p.st.ListTasksDueOn(ctx, today)
	if err != nil {
		return "", err
	}
	overdue, err := p.st.ListOverdue(ctx, today)
	if err != nil {
		return "", err
	}
	goals, err := p.st.ListGoals(ctx, domain.GoalActive, 5)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "☀️ Bom dia! Plano de %s, %s.\n", now.Format("02/01"), weekdayPT(now.Weekday()))

	if len(overdue) > 0 {
		fmt.Fprintf(&b, "\n⚠️ Atrasadas (%d)\n", len(overdue))
		writeTasks(&b, overdue, true)
	}

	if len(todayTasks) > 0 {
		fmt.Fprintf(&b, "\n🗓 Para hoje (%d)\n", len(todayTasks))
		writeTasks(&b, todayTasks, false)
	} else {
		b.WriteString("\n🗓 Nada marcado para hoje.\n")
	}

	if len(goals) > 0 {
		b.WriteString("\n🎯 Metas em andamento\n")
		for _, g := range goals {
			fmt.Fprintf(&b, "• #%d %s — %d%%\n", g.ID, g.Title, g.ProgressPercent())
		}
	}

	b.WriteString("\nEscolha por onde começar e me diga se quiser ajustar o dia.")
	return b.String(), nil
}

// Evening monta o check-in da noite: o que foi feito e o que ficou pendente.
func (p *Planner) Evening(ctx context.Context) (string, error) {
	now := p.now().In(p.loc)
	today := now.Format(domain.DateLayout)
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, p.loc)

	done, err := p.st.DoneTasksSince(ctx, startOfDay)
	if err != nil {
		return "", err
	}
	pending, err := p.st.ListTasksDueOn(ctx, today)
	if err != nil {
		return "", err
	}
	tomorrow := now.AddDate(0, 0, 1).Format(domain.DateLayout)
	tomorrowTasks, err := p.st.ListTasksDueOn(ctx, tomorrow)
	if err != nil {
		return "", err
	}
	overdue, err := p.st.ListOverdue(ctx, today)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString("🌙 Check-in da noite\n")

	if len(done) > 0 {
		fmt.Fprintf(&b, "\n✅ Concluídas hoje (%d)\n", len(done))
		for _, t := range done {
			fmt.Fprintf(&b, "• %s\n", t.Title)
		}
	} else {
		b.WriteString("\n✅ Nenhuma tarefa concluída hoje. Tudo bem, amanhã é outro dia.\n")
	}

	if len(pending) > 0 {
		fmt.Fprintf(&b, "\n⏳ Ainda para hoje (%d)\n", len(pending))
		writeTasks(&b, pending, false)
	}

	if len(overdue) > 0 {
		fmt.Fprintf(&b, "\n⚠️ Atrasadas (%d)\n", len(overdue))
		writeTasks(&b, overdue, true)
	}

	if len(tomorrowTasks) > 0 {
		fmt.Fprintf(&b, "\n📅 Amanhã (%d)\n", len(tomorrowTasks))
		writeTasks(&b, tomorrowTasks, false)
	}

	switch {
	case len(pending) > 0 || len(overdue) > 0:
		b.WriteString("\nQuer que eu adie alguma pendência ou reorganize o dia? É só pedir.")
	case len(done) > 0:
		b.WriteString("\nDia encerrado. Descanse bem. 👏")
	default:
		b.WriteString("\nQuer planejar amanhã? Me diga o que precisa entrar na lista.")
	}
	return b.String(), nil
}

// Weekly monta a revisão da semana: números, metas e pendências antigas.
func (p *Planner) Weekly(ctx context.Context) (string, error) {
	now := p.now().In(p.loc)
	today := now.Format(domain.DateLayout)
	weekStart := startOfWeek(now).Format(domain.DateLayout)
	start := startOfWeek(now)

	stats, err := p.st.Snapshot(ctx, today, weekStart)
	if err != nil {
		return "", err
	}
	done, err := p.st.DoneTasksSince(ctx, start)
	if err != nil {
		return "", err
	}
	goals, err := p.st.ListGoals(ctx, domain.GoalActive, 10)
	if err != nil {
		return "", err
	}
	overdue, err := p.st.ListOverdue(ctx, today)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString("📊 Revisão da semana\n\n")
	fmt.Fprintf(&b, "• Concluídas: %d\n", stats.DoneWeek)
	fmt.Fprintf(&b, "• Criadas: %d\n", stats.CreatedWeek)
	fmt.Fprintf(&b, "• Abertas agora: %d\n", stats.Open)
	fmt.Fprintf(&b, "• Atrasadas: %d\n", stats.Overdue)

	if len(goals) > 0 {
		b.WriteString("\n🎯 Metas\n")
		for _, g := range goals {
			fmt.Fprintf(&b, "• #%d %s — %d%% (%d/%d tarefas)\n",
				g.ID, g.Title, g.ProgressPercent(), g.DoneTasks, g.TotalTasks)
			if g.TargetDate != "" {
				fmt.Fprintf(&b, "  prazo: %s\n", domain.DateBR(g.TargetDate))
			}
		}
	} else {
		b.WriteString("\n🎯 Nenhuma meta ativa. Quer criar uma para a próxima semana?\n")
	}

	if len(done) > 0 {
		fmt.Fprintf(&b, "\n✅ Entregas da semana (%d)\n", len(done))
		writeTasks(&b, done, false)
	}

	if len(overdue) > 0 {
		fmt.Fprintf(&b, "\n⚠️ Atrasadas que pedem decisão (%d)\n", len(overdue))
		writeTasks(&b, overdue, true)
		b.WriteString("\nPodemos remarcar, dividir ou cancelar o que não faz mais sentido.")
	}

	b.WriteString("\nQual é o foco da próxima semana?")
	return b.String(), nil
}

// Reminder formata um lembrete pontual de uma tarefa.
func (p *Planner) Reminder(t domain.Task) string {
	var b strings.Builder
	fmt.Fprintf(&b, "⏰ Lembrete: #%d %s", t.ID, t.Title)
	var tags []string
	if t.DueTime != "" {
		tags = append(tags, "às "+t.DueTime)
	}
	if t.DueDate != "" {
		tags = append(tags, domain.DueLabel(t.DueDate, p.now().In(p.loc)))
	}
	if len(tags) > 0 {
		b.WriteString(" — " + strings.Join(tags, ", "))
	}
	if t.GoalTitle != "" {
		fmt.Fprintf(&b, "\nMeta: %s", t.GoalTitle)
	}
	b.WriteString("\n\nResponda /concluir " + fmt.Sprint(t.ID) + " quando terminar.")
	return b.String()
}

func writeTasks(b *strings.Builder, tasks []domain.Task, showDue bool) {
	for i, t := range tasks {
		if i == maxLines {
			fmt.Fprintf(b, "• … e mais %d\n", len(tasks)-maxLines)
			break
		}
		b.WriteString("• " + taskLine(t, showDue) + "\n")
	}
}

func taskLine(t domain.Task, showDue bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#%d %s", t.ID, t.Title)
	var tags []string
	if t.DueTime != "" {
		tags = append(tags, t.DueTime)
	}
	if t.Priority == domain.PriorityHigh {
		tags = append(tags, "prioridade alta")
	}
	if showDue && t.DueDate != "" {
		tags = append(tags, domain.DueLabel(t.DueDate, time.Now()))
	}
	if t.GoalTitle != "" {
		tags = append(tags, "meta: "+t.GoalTitle)
	}
	if len(tags) > 0 {
		b.WriteString(" — " + strings.Join(tags, ", "))
	}
	return b.String()
}

func startOfWeek(t time.Time) time.Time {
	wd := int(t.Weekday())
	if wd == 0 {
		wd = 7 // domingo fecha a semana
	}
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	return d.AddDate(0, 0, -(wd - 1))
}

var weekdays = [...]string{
	"domingo", "segunda-feira", "terça-feira", "quarta-feira",
	"quinta-feira", "sexta-feira", "sábado",
}

func weekdayPT(d time.Weekday) string {
	if int(d) < 0 || int(d) >= len(weekdays) {
		return ""
	}
	return weekdays[d]
}
