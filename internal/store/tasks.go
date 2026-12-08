package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"agente-tarefas/internal/domain"
)

const taskColumns = `t.id, t.title, t.notes, t.goal_id, COALESCE(g.title, ''),
	t.priority, t.status, COALESCE(t.due_date, ''), COALESCE(t.due_time, ''),
	t.remind_at, t.reminder_sent, t.estimate_min,
	t.created_at, t.updated_at, t.completed_at`

const taskFrom = `FROM tasks t LEFT JOIN goals g ON g.id = t.goal_id`

type scanner interface {
	Scan(dest ...any) error
}

func scanTask(sc scanner) (domain.Task, error) {
	var (
		t            domain.Task
		goalID       sql.NullInt64
		priority     int
		remindAt     sql.NullString
		reminderSent int
		createdAt    string
		updatedAt    string
		completedAt  sql.NullString
	)
	err := sc.Scan(
		&t.ID, &t.Title, &t.Notes, &goalID, &t.GoalTitle,
		&priority, &t.Status, &t.DueDate, &t.DueTime,
		&remindAt, &reminderSent, &t.EstimateMin,
		&createdAt, &updatedAt, &completedAt,
	)
	if err != nil {
		return domain.Task{}, err
	}
	if goalID.Valid {
		v := goalID.Int64
		t.GoalID = &v
	}
	t.Priority = domain.Priority(priority)
	t.ReminderSent = reminderSent != 0
	if remindAt.Valid {
		tt := parseTime(remindAt.String)
		t.RemindAt = &tt
	}
	t.CreatedAt = parseTime(createdAt)
	t.UpdatedAt = parseTime(updatedAt)
	if completedAt.Valid {
		tt := parseTime(completedAt.String)
		t.CompletedAt = &tt
	}
	return t, nil
}

// CreateTask insere uma tarefa e devolve o ID.
func (s *Store) CreateTask(ctx context.Context, t domain.Task) (int64, error) {
	if strings.TrimSpace(t.Title) == "" {
		return 0, errors.New("título da tarefa vazio")
	}
	if !t.Priority.Valid() {
		t.Priority = domain.PriorityMedium
	}
	if t.Status == "" {
		t.Status = domain.StatusOpen
	}
	now := time.Now()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO tasks
			(title, notes, goal_id, priority, status, due_date, due_time, remind_at,
			 reminder_sent, estimate_min, created_at, updated_at, completed_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.Title, t.Notes, nullableInt64(t.GoalID), int(t.Priority), string(t.Status),
		nullString(t.DueDate), nullString(t.DueTime), nullTime(t.RemindAt),
		boolInt(t.ReminderSent), t.EstimateMin, timeText(now), timeText(now), nullTime(t.CompletedAt),
	)
	if err != nil {
		return 0, fmt.Errorf("inserir tarefa: %w", err)
	}
	return res.LastInsertId()
}

// UpdateTask atualiza os campos editáveis de uma tarefa aberta.
func (s *Store) UpdateTask(ctx context.Context, t domain.Task) error {
	if t.ID == 0 {
		return errors.New("tarefa sem ID")
	}
	if strings.TrimSpace(t.Title) == "" {
		return errors.New("título da tarefa vazio")
	}
	if !t.Priority.Valid() {
		t.Priority = domain.PriorityMedium
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE tasks SET
			title = ?, notes = ?, goal_id = ?, priority = ?, status = ?,
			due_date = ?, due_time = ?, remind_at = ?, reminder_sent = ?,
			estimate_min = ?, updated_at = ?, completed_at = ?
		 WHERE id = ?`,
		t.Title, t.Notes, nullableInt64(t.GoalID), int(t.Priority), string(t.Status),
		nullString(t.DueDate), nullString(t.DueTime), nullTime(t.RemindAt),
		boolInt(t.ReminderSent), t.EstimateMin, timeText(time.Now()), nullTime(t.CompletedAt),
		t.ID,
	)
	if err != nil {
		return fmt.Errorf("atualizar tarefa: %w", err)
	}
	return s.mustAffect(res, "tarefa")
}

// GetTask busca uma tarefa pelo ID.
func (s *Store) GetTask(ctx context.Context, id int64) (domain.Task, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+taskColumns+` `+taskFrom+` WHERE t.id = ?`, id)
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Task{}, ErrNotFound
	}
	if err != nil {
		return domain.Task{}, fmt.Errorf("buscar tarefa: %w", err)
	}
	return t, nil
}

// CompleteTask marca a tarefa como concluída.
func (s *Store) CompleteTask(ctx context.Context, id int64) error {
	now := timeText(time.Now())
	res, err := s.db.ExecContext(ctx,
		`UPDATE tasks SET status = ?, completed_at = ?, updated_at = ?, reminder_sent = 1 WHERE id = ?`,
		string(domain.StatusDone), now, now, id)
	if err != nil {
		return fmt.Errorf("concluir tarefa: %w", err)
	}
	return s.mustAffect(res, "tarefa")
}

// RescheduleTask move prazo/horário/lembrete de uma tarefa e reabre o lembrete.
func (s *Store) RescheduleTask(ctx context.Context, id int64, dueDate, dueTime string, remindAt *time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE tasks SET due_date = ?, due_time = ?, remind_at = ?, reminder_sent = 0,
		 status = CASE WHEN status = 'done' THEN 'open' ELSE status END,
		 completed_at = CASE WHEN status = 'done' THEN NULL ELSE completed_at END,
		 updated_at = ?
		 WHERE id = ?`,
		nullString(dueDate), nullString(dueTime), nullTime(remindAt), timeText(time.Now()), id)
	if err != nil {
		return fmt.Errorf("reagendar tarefa: %w", err)
	}
	return s.mustAffect(res, "tarefa")
}

// DeleteTask remove uma tarefa.
func (s *Store) DeleteTask(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM tasks WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("remover tarefa: %w", err)
	}
	return s.mustAffect(res, "tarefa")
}

// ListOpenTasks devolve todas as tarefas abertas ordenadas por prazo.
func (s *Store) ListOpenTasks(ctx context.Context, limit int) ([]domain.Task, error) {
	return s.listTasks(ctx,
		`WHERE t.status = 'open' ORDER BY (t.due_date IS NULL), t.due_date, t.priority, t.id`, limit)
}

// ListTasksDueOn devolve tarefas abertas com prazo exatamente em date (YYYY-MM-DD).
func (s *Store) ListTasksDueOn(ctx context.Context, date string) ([]domain.Task, error) {
	return s.listTasks(ctx,
		`WHERE t.status = 'open' AND t.due_date = ? ORDER BY t.due_time, t.priority, t.id`, 0, date)
}

// ListOverdue devolve tarefas abertas com prazo anterior a today.
func (s *Store) ListOverdue(ctx context.Context, today string) ([]domain.Task, error) {
	return s.listTasks(ctx,
		`WHERE t.status = 'open' AND t.due_date IS NOT NULL AND t.due_date < ?
		 ORDER BY t.due_date, t.priority, t.id`, 0, today)
}

// ListTasksBetween devolve tarefas com prazo no intervalo [from, to].
func (s *Store) ListTasksBetween(ctx context.Context, from, to string) ([]domain.Task, error) {
	return s.listTasks(ctx,
		`WHERE t.status = 'open' AND t.due_date IS NOT NULL AND t.due_date BETWEEN ? AND ?
		 ORDER BY t.due_date, t.due_time, t.priority, t.id`, 0, from, to)
}

// ListTasksByGoal devolve tarefas de uma meta.
func (s *Store) ListTasksByGoal(ctx context.Context, goalID int64) ([]domain.Task, error) {
	return s.listTasks(ctx,
		`WHERE t.goal_id = ? ORDER BY t.status, (t.due_date IS NULL), t.due_date, t.priority`, 0, goalID)
}

// ListRecentCompleted devolve as últimas tarefas concluídas.
func (s *Store) ListRecentCompleted(ctx context.Context, limit int) ([]domain.Task, error) {
	return s.listTasks(ctx,
		`WHERE t.status = 'done' ORDER BY t.completed_at DESC, t.id DESC`, limit)
}

func (s *Store) listTasks(ctx context.Context, where string, limit int, args ...any) ([]domain.Task, error) {
	q := `SELECT ` + taskColumns + ` ` + taskFrom + ` ` + where
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("listar tarefas: %w", err)
	}
	defer rows.Close()

	var out []domain.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("ler tarefa: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DueReminders devolve lembretes vencidos ainda não enviados.
func (s *Store) DueReminders(ctx context.Context, now time.Time, limit int) ([]domain.Task, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+taskColumns+` `+taskFrom+`
		 WHERE t.status = 'open' AND t.reminder_sent = 0
		   AND t.remind_at IS NOT NULL AND t.remind_at <= ?
		 ORDER BY t.remind_at LIMIT ?`, timeText(now), limit)
	if err != nil {
		return nil, fmt.Errorf("listar lembretes: %w", err)
	}
	defer rows.Close()

	var out []domain.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("ler lembrete: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// MarkReminderSent evita reenvio do mesmo lembrete.
func (s *Store) MarkReminderSent(ctx context.Context, id int64) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET reminder_sent = 1 WHERE id = ?`, id); err != nil {
		return fmt.Errorf("marcar lembrete: %w", err)
	}
	return nil
}

// DoneTasksSince devolve tarefas concluídas a partir de since.
func (s *Store) DoneTasksSince(ctx context.Context, since time.Time) ([]domain.Task, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+taskColumns+` `+taskFrom+`
		 WHERE t.status = 'done' AND t.completed_at >= ?
		 ORDER BY t.completed_at`, timeText(since))
	if err != nil {
		return nil, fmt.Errorf("listar concluídas: %w", err)
	}
	defer rows.Close()

	var out []domain.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("ler concluída: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) mustAffect(res sql.Result, what string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("verificar %s: %w", what, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func nullableInt64(v *int64) any {
	if v == nil || *v == 0 {
		return nil
	}
	return *v
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
