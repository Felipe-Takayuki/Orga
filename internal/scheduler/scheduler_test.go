package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agente-tarefas/internal/domain"
	"agente-tarefas/internal/planner"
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

type fakeNotifier struct {
	mu   sync.Mutex
	sent []string
	fail bool
}

func (f *fakeNotifier) Send(_ context.Context, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("falha simulada")
	}
	f.sent = append(f.sent, text)
	return nil
}

func (f *fakeNotifier) messages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent...)
}

func newTestScheduler(t *testing.T) (*Scheduler, *store.Store, *fakeNotifier) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"), testLoc)
	if err != nil {
		t.Fatalf("abrir banco: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("migrar: %v", err)
	}

	n := &fakeNotifier{}
	sc := New(st, planner.New(st, testLoc), n, testLoc, nil, time.Minute)
	return sc, st, n
}

func TestCheckRemindersSendsAndMarks(t *testing.T) {
	sc, st, n := newTestScheduler(t)
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, testLoc)
	sc.SetClock(func() time.Time { return now })
	ctx := context.Background()

	remindAt := now.Add(-2 * time.Minute)
	id, err := st.CreateTask(ctx, domain.Task{
		Title:    "tomar remédio",
		DueDate:  "2026-12-08",
		DueTime:  "09:00",
		RemindAt: &remindAt,
	})
	if err != nil {
		t.Fatal(err)
	}

	sc.CheckReminders(ctx)

	msgs := n.messages()
	if len(msgs) != 1 {
		t.Fatalf("mensagens enviadas = %d, quer 1: %v", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0], "tomar remédio") {
		t.Errorf("lembrete inesperado: %s", msgs[0])
	}

	// Segundo tick não deve reenviar.
	sc.CheckReminders(ctx)
	if got := len(n.messages()); got != 1 {
		t.Fatalf("reenviou lembrete: %d mensagens", got)
	}

	task, err := st.GetTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !task.ReminderSent {
		t.Error("lembrete não foi marcado como enviado")
	}
}

func TestCheckRemindersRetriesOnSendFailure(t *testing.T) {
	sc, st, n := newTestScheduler(t)
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, testLoc)
	sc.SetClock(func() time.Time { return now })
	ctx := context.Background()

	remindAt := now.Add(-time.Minute)
	id, err := st.CreateTask(ctx, domain.Task{Title: "ligar para o banco", RemindAt: &remindAt})
	if err != nil {
		t.Fatal(err)
	}

	n.fail = true
	sc.CheckReminders(ctx)
	if len(n.messages()) != 0 {
		t.Fatal("não deveria enviar com falha")
	}
	task, err := st.GetTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if task.ReminderSent {
		t.Fatal("não deveria marcar lembrete quando o envio falha")
	}

	n.fail = false
	sc.CheckReminders(ctx)
	if len(n.messages()) != 1 {
		t.Fatalf("mensagens após retry = %d, quer 1", len(n.messages()))
	}
}
