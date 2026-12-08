package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"agente-tarefas/internal/domain"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	loc, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		t.Fatalf("carregar fuso: %v", err)
	}
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "test.db"), loc)
	if err != nil {
		t.Fatalf("abrir banco: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("migrar: %v", err)
	}
	return s
}

func TestTaskLifecycle(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	remind := time.Date(2026, 12, 8, 9, 0, 0, 0, s.Location()).UTC()
	id, err := s.CreateTask(ctx, domain.Task{
		Title:       "  Enviar   proposta ",
		Notes:       "cliente X",
		Priority:    domain.PriorityHigh,
		DueDate:     "2026-12-08",
		DueTime:     "09:00",
		RemindAt:    &remind,
		EstimateMin: 30,
	})
	if err != nil {
		t.Fatalf("criar tarefa: %v", err)
	}

	got, err := s.GetTask(ctx, id)
	if err != nil {
		t.Fatalf("buscar tarefa: %v", err)
	}
	if got.Title != "  Enviar   proposta " {
		t.Errorf("título inesperado: %q", got.Title)
	}
	if got.Priority != domain.PriorityHigh {
		t.Errorf("prioridade = %d", got.Priority)
	}
	if got.RemindAt == nil || !got.RemindAt.Equal(remind) {
		t.Errorf("lembrete = %v, esperado %v", got.RemindAt, remind)
	}

	due, err := s.DueReminders(ctx, remind.Add(time.Minute), 10)
	if err != nil {
		t.Fatalf("lembretes: %v", err)
	}
	if len(due) != 1 || due[0].ID != id {
		t.Fatalf("lembretes = %+v", due)
	}

	if err := s.MarkReminderSent(ctx, id); err != nil {
		t.Fatalf("marcar lembrete: %v", err)
	}
	due, err = s.DueReminders(ctx, remind.Add(time.Minute), 10)
	if err != nil {
		t.Fatalf("lembretes 2: %v", err)
	}
	if len(due) != 0 {
		t.Fatalf("lembrete reenviado: %+v", due)
	}

	if err := s.CompleteTask(ctx, id); err != nil {
		t.Fatalf("concluir: %v", err)
	}
	got, err = s.GetTask(ctx, id)
	if err != nil {
		t.Fatalf("buscar 2: %v", err)
	}
	if got.Status != domain.StatusDone || got.CompletedAt == nil {
		t.Fatalf("tarefa não concluída: %+v", got)
	}
}

func TestListsAndReschedule(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	mustCreate := func(task domain.Task) int64 {
		id, err := s.CreateTask(ctx, task)
		if err != nil {
			t.Fatalf("criar: %v", err)
		}
		return id
	}
	mustCreate(domain.Task{Title: "hoje", DueDate: "2026-12-08", Priority: domain.PriorityMedium})
	overdueID := mustCreate(domain.Task{Title: "atrasada", DueDate: "2026-12-05", Priority: domain.PriorityHigh})
	mustCreate(domain.Task{Title: "sem prazo", Priority: domain.PriorityLow})
	mustCreate(domain.Task{Title: "futura", DueDate: "2026-12-20"})

	today, err := s.ListTasksDueOn(ctx, "2026-12-08")
	if err != nil || len(today) != 1 || today[0].Title != "hoje" {
		t.Fatalf("hoje = %+v, err=%v", today, err)
	}
	overdue, err := s.ListOverdue(ctx, "2026-12-08")
	if err != nil || len(overdue) != 1 || overdue[0].ID != overdueID {
		t.Fatalf("atrasadas = %+v, err=%v", overdue, err)
	}
	open, err := s.ListOpenTasks(ctx, 0)
	if err != nil || len(open) != 4 {
		t.Fatalf("abertas = %d, err=%v", len(open), err)
	}
	week, err := s.ListTasksBetween(ctx, "2026-12-07", "2026-12-14")
	if err != nil || len(week) != 1 {
		t.Fatalf("semana = %+v, err=%v", week, err)
	}

	if err := s.RescheduleTask(ctx, overdueID, "2026-12-09", "10:00", nil); err != nil {
		t.Fatalf("reagendar: %v", err)
	}
	got, err := s.GetTask(ctx, overdueID)
	if err != nil {
		t.Fatalf("buscar: %v", err)
	}
	if got.DueDate != "2026-12-09" || got.DueTime != "10:00" || got.ReminderSent {
		t.Fatalf("reagendamento = %+v", got)
	}

	if _, err := s.GetTask(ctx, 99999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("esperava ErrNotFound, veio %v", err)
	}
}

func TestGoalsAndMilestones(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	gid, err := s.CreateGoal(ctx, domain.Goal{Title: "Aprender Go", Description: "projetos reais", TargetDate: "2027-03-01"})
	if err != nil {
		t.Fatalf("criar meta: %v", err)
	}
	if _, err := s.CreateMilestone(ctx, domain.Milestone{GoalID: gid, Title: "Fase 1", DueDate: "2026-12-31"}); err != nil {
		t.Fatalf("criar marco: %v", err)
	}
	for _, title := range []string{"a", "b"} {
		if _, err := s.CreateTask(ctx, domain.Task{Title: title, GoalID: &gid}); err != nil {
			t.Fatalf("criar tarefa: %v", err)
		}
	}
	tasks, err := s.ListTasksByGoal(ctx, gid)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("tarefas da meta = %+v, err=%v", tasks, err)
	}
	done := tasks[0]
	if err := s.CompleteTask(ctx, done.ID); err != nil {
		t.Fatalf("concluir: %v", err)
	}

	g, err := s.GetGoal(ctx, gid)
	if err != nil {
		t.Fatalf("buscar meta: %v", err)
	}
	if g.TotalTasks != 2 || g.DoneTasks != 1 || g.ProgressPercent() != 50 {
		t.Fatalf("progresso = %+v", g)
	}
	if len(g.Milestones) != 1 {
		t.Fatalf("marcos = %+v", g.Milestones)
	}

	goals, err := s.ListGoals(ctx, domain.GoalActive, 0)
	if err != nil || len(goals) != 1 {
		t.Fatalf("metas = %+v, err=%v", goals, err)
	}
}

func TestMessagesAndSnapshot(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	if err := s.SaveMessage(ctx, 1, "user", "oi"); err != nil {
		t.Fatalf("salvar: %v", err)
	}
	if err := s.SaveMessage(ctx, 1, "assistant", "olá"); err != nil {
		t.Fatalf("salvar: %v", err)
	}
	msgs, err := s.RecentMessages(ctx, 1, 10)
	if err != nil || len(msgs) != 2 || msgs[0].Content != "oi" || msgs[1].Content != "olá" {
		t.Fatalf("mensagens = %+v, err=%v", msgs, err)
	}

	if _, err := s.CreateTask(ctx, domain.Task{Title: "atrasada", DueDate: "2026-12-01"}); err != nil {
		t.Fatalf("criar: %v", err)
	}
	if _, err := s.CreateTask(ctx, domain.Task{Title: "hoje", DueDate: "2026-12-08"}); err != nil {
		t.Fatalf("criar: %v", err)
	}
	if _, err := s.CreateGoal(ctx, domain.Goal{Title: "meta"}); err != nil {
		t.Fatalf("meta: %v", err)
	}

	st, err := s.Snapshot(ctx, "2026-12-08", "2026-12-07")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if st.Open != 2 || st.Overdue != 1 || st.DueToday != 1 || st.ActiveGoals != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestBackup(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	if _, err := s.CreateTask(ctx, domain.Task{Title: "x"}); err != nil {
		t.Fatalf("criar: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "backup.db")
	if err := s.Backup(ctx, dest); err != nil {
		t.Fatalf("backup: %v", err)
	}
	if err := s.Backup(ctx, dest); err == nil {
		t.Fatalf("esperava erro ao sobrescrever backup")
	}
}
