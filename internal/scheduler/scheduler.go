// Package scheduler dispara lembretes pontuais e as rotinas diárias/semanais
// que não dependem do LLM.
package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/robfig/cron/v3"

	"agente-tarefas/internal/planner"
	"agente-tarefas/internal/store"
)

// Notifier é o canal de saída das mensagens (o bot do Telegram).
type Notifier interface {
	Send(ctx context.Context, text string) error
}

// Scheduler junta store, planner e notificador.
type Scheduler struct {
	st   *store.Store
	p    *planner.Planner
	n    Notifier
	loc  *time.Location
	log  *slog.Logger
	now  func() time.Time
	tick time.Duration
}

// New cria o scheduler. tick é o intervalo de checagem de lembretes
// (padrão: 1 minuto).
func New(st *store.Store, p *planner.Planner, n Notifier, loc *time.Location, log *slog.Logger, tick time.Duration) *Scheduler {
	if loc == nil {
		loc = time.Local
	}
	if log == nil {
		log = slog.Default()
	}
	if tick <= 0 {
		tick = time.Minute
	}
	return &Scheduler{
		st:   st,
		p:    p,
		n:    n,
		loc:  loc,
		log:  log,
		now:  time.Now,
		tick: tick,
	}
}

// SetClock injeta um relógio determinístico nos testes.
func (s *Scheduler) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// Run inicia as rotinas e os lembretes; retorna quando ctx é cancelado.
func (s *Scheduler) Run(ctx context.Context) {
	c := cron.New(cron.WithLocation(s.loc))

	entries := []struct {
		spec string
		name string
		fn   func(context.Context) (string, error)
	}{
		{"30 7 * * *", "plano diário", s.p.Morning},
		{"30 20 * * *", "check-in da noite", s.p.Evening},
		{"0 18 * * 0", "revisão semanal", s.p.Weekly},
	}
	for _, e := range entries {
		name, fn := e.name, e.fn
		if _, err := c.AddFunc(e.spec, func() { s.deliver(ctx, name, fn) }); err != nil {
			s.log.Error("agendar rotina", "rotina", name, "erro", err)
		}
	}
	c.Start()
	defer c.Stop()
	s.log.Info("scheduler iniciado", "fuso", s.loc.String())

	// Primeira checagem imediata, para não esperar o primeiro tick.
	s.checkReminders(ctx)

	ticker := time.NewTicker(s.tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			s.log.Info("scheduler encerrado")
			return
		case <-ticker.C:
			s.checkReminders(ctx)
		}
	}
}

// CheckReminders processa os lembretes vencidos uma vez (usado nos testes).
func (s *Scheduler) CheckReminders(ctx context.Context) {
	s.checkReminders(ctx)
}

func (s *Scheduler) checkReminders(ctx context.Context) {
	now := s.now()
	tasks, err := s.st.DueReminders(ctx, now, 20)
	if err != nil {
		s.log.Error("buscar lembretes", "erro", err)
		return
	}
	for _, t := range tasks {
		if ctx.Err() != nil {
			return
		}
		if err := s.n.Send(ctx, s.p.Reminder(t)); err != nil {
			s.log.Error("enviar lembrete", "tarefa", t.ID, "erro", err)
			continue
		}
		if err := s.st.MarkReminderSent(ctx, t.ID); err != nil {
			s.log.Error("marcar lembrete como enviado", "tarefa", t.ID, "erro", err)
			continue
		}
		s.log.Info("lembrete enviado", "tarefa", t.ID)
	}
}

func (s *Scheduler) deliver(ctx context.Context, name string, fn func(context.Context) (string, error)) {
	if ctx.Err() != nil {
		return
	}
	text, err := fn(ctx)
	if err != nil {
		s.log.Error("montar rotina", "rotina", name, "erro", err)
		return
	}
	if err := s.n.Send(ctx, text); err != nil {
		s.log.Error("enviar rotina", "rotina", name, "erro", err)
		return
	}
	s.log.Info("rotina enviada", "rotina", name)
}
