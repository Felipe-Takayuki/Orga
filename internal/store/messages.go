package store

import (
	"context"
	"fmt"
	"time"
)

// SaveMessage registra uma mensagem do histórico de conversa.
func (s *Store) SaveMessage(ctx context.Context, chatID int64, role, content string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO messages (chat_id, role, content, created_at) VALUES (?,?,?,?)`,
		chatID, role, content, timeText(time.Now()))
	if err != nil {
		return fmt.Errorf("salvar mensagem: %w", err)
	}
	return nil
}

// RecentMessages devolve as últimas mensagens do chat em ordem cronológica.
func (s *Store) RecentMessages(ctx context.Context, chatID int64, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = 6
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT role, content, created_at FROM (
			SELECT id, role, content, created_at FROM messages
			WHERE chat_id = ? ORDER BY id DESC LIMIT ?
		 ) ORDER BY id`, chatID, limit)
	if err != nil {
		return nil, fmt.Errorf("listar mensagens: %w", err)
	}
	defer rows.Close()

	var out []Message
	for rows.Next() {
		var m Message
		var createdAt string
		if err := rows.Scan(&m.Role, &m.Content, &createdAt); err != nil {
			return nil, fmt.Errorf("ler mensagem: %w", err)
		}
		m.CreatedAt = parseTime(createdAt)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ClearMessages apaga apenas o histórico de conversa do chatID informado.
func (s *Store) ClearMessages(ctx context.Context, chatID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM messages WHERE chat_id = ?`, chatID)
	if err != nil {
		return fmt.Errorf("limpar mensagens: %w", err)
	}
	return nil
}

// Message é uma linha do histórico de conversa.
type Message struct {
	Role      string
	Content   string
	CreatedAt time.Time
}

// Stats resume números usados no dashboard e nos check-ins.
type Stats struct {
	Open        int
	Overdue     int
	DueToday    int
	DoneToday   int
	DoneWeek    int
	CreatedWeek int
	ActiveGoals int
}

// Snapshot calcula as estatísticas para today (YYYY-MM-DD) e weekStart (YYYY-MM-DD).
func (s *Store) Snapshot(ctx context.Context, today, weekStart string) (Stats, error) {
	var st Stats
	err := s.db.QueryRowContext(ctx,
		`SELECT
			(SELECT COUNT(1) FROM tasks WHERE status = 'open'),
			(SELECT COUNT(1) FROM tasks WHERE status = 'open' AND due_date IS NOT NULL AND due_date < ?),
			(SELECT COUNT(1) FROM tasks WHERE status = 'open' AND due_date = ?),
			(SELECT COUNT(1) FROM tasks WHERE status = 'done' AND substr(completed_at,1,10) = ?),
			(SELECT COUNT(1) FROM tasks WHERE status = 'done' AND substr(completed_at,1,10) >= ?),
			(SELECT COUNT(1) FROM tasks WHERE substr(created_at,1,10) >= ?),
			(SELECT COUNT(1) FROM goals WHERE status = 'active')`,
		today, today, today, weekStart, weekStart).Scan(
		&st.Open, &st.Overdue, &st.DueToday, &st.DoneToday, &st.DoneWeek, &st.CreatedWeek, &st.ActiveGoals)
	if err != nil {
		return Stats{}, fmt.Errorf("calcular estatísticas: %w", err)
	}
	return st, nil
}
