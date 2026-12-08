package planner

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func newTestPlanner(t *testing.T) (*Planner, *store.Store) {
	t.Helper()
	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"), testLoc)
	if err != nil {
		t.Fatalf("abrir banco: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("migrar: %v", err)
	}
	return New(s, testLoc), s
}

func fixedClock(t time.Time) func() time.Time {
	return func() time.Time { return t }
}

func TestMorningShowsTodayAndOverdue(t *testing.T) {
	p, st := newTestPlanner(t)
	now := time.Date(2026, 12, 8, 7, 30, 0, 0, testLoc)
	p.SetClock(fixedClock(now))
	ctx := context.Background()

	if _, err := st.CreateTask(ctx, domain.Task{Title: "pagar conta", DueDate: "2026-12-06", Priority: domain.PriorityHigh}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(ctx, domain.Task{Title: "reunião", DueDate: "2026-12-08", DueTime: "10:00"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateGoal(ctx, domain.Goal{Title: "correr 5 km", TargetDate: "2026-12-31"}); err != nil {
		t.Fatal(err)
	}

	text, err := p.Morning(ctx)
	if err != nil {
		t.Fatalf("montar plano: %v", err)
	}
	for _, want := range []string{"Bom dia", "Atrasadas (1)", "pagar conta", "Para hoje (1)", "reunião", "correr 5 km"} {
		if !strings.Contains(text, want) {
			t.Errorf("plano sem %q:\n%s", want, text)
		}
	}
}

func TestEveningReportsDoneAndTomorrow(t *testing.T) {
	p, st := newTestPlanner(t)
	now := time.Date(2026, 12, 8, 20, 30, 0, 0, testLoc)
	p.SetClock(fixedClock(now))
	ctx := context.Background()

	doneID, err := st.CreateTask(ctx, domain.Task{Title: "enviar relatório", DueDate: "2026-12-08"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteTask(ctx, doneID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(ctx, domain.Task{Title: "academia", DueDate: "2026-12-09"}); err != nil {
		t.Fatal(err)
	}

	text, err := p.Evening(ctx)
	if err != nil {
		t.Fatalf("montar check-in: %v", err)
	}
	for _, want := range []string{"Check-in", "Concluídas hoje (1)", "enviar relatório", "Amanhã (1)", "academia"} {
		if !strings.Contains(text, want) {
			t.Errorf("check-in sem %q:\n%s", want, text)
		}
	}
}

func TestWeeklyUsesWeekStart(t *testing.T) {
	p, st := newTestPlanner(t)
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, testLoc) // domingo
	p.SetClock(fixedClock(now))
	ctx := context.Background()

	doneID, err := st.CreateTask(ctx, domain.Task{Title: "revisar contrato"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteTask(ctx, doneID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateGoal(ctx, domain.Goal{Title: "lançar MVP"}); err != nil {
		t.Fatal(err)
	}

	if got := startOfWeek(now).Format(domain.DateLayout); got != "2026-12-07" {
		t.Fatalf("início da semana = %s, quer 2026-12-07", got)
	}

	text, err := p.Weekly(ctx)
	if err != nil {
		t.Fatalf("montar revisão: %v", err)
	}
	for _, want := range []string{"Revisão da semana", "Concluídas:", "lançar MVP"} {
		if !strings.Contains(text, want) {
			t.Errorf("revisão sem %q:\n%s", want, text)
		}
	}
}

func TestReminderMentionsTaskAndCommand(t *testing.T) {
	p, _ := newTestPlanner(t)
	p.SetClock(fixedClock(time.Date(2026, 12, 8, 9, 0, 0, 0, testLoc)))

	text := p.Reminder(domain.Task{ID: 7, Title: "tomar remédio", DueDate: "2026-12-08", DueTime: "09:00"})
	for _, want := range []string{"#7", "tomar remédio", "09:00", "/concluir 7"} {
		if !strings.Contains(text, want) {
			t.Errorf("lembrete sem %q:\n%s", want, text)
		}
	}
}
