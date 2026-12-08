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

const goalColumns = `g.id, g.title, g.description, COALESCE(g.target_date, ''), g.status,
	g.created_at, g.updated_at,
	(SELECT COUNT(1) FROM tasks t WHERE t.goal_id = g.id),
	(SELECT COUNT(1) FROM tasks t WHERE t.goal_id = g.id AND t.status = 'done')`

func scanGoal(sc scanner) (domain.Goal, error) {
	var (
		g          domain.Goal
		createdAt  string
		updatedAt  string
		totalTasks int
		doneTasks  int
	)
	err := sc.Scan(&g.ID, &g.Title, &g.Description, &g.TargetDate, &g.Status,
		&createdAt, &updatedAt, &totalTasks, &doneTasks)
	if err != nil {
		return domain.Goal{}, err
	}
	g.CreatedAt = parseTime(createdAt)
	g.UpdatedAt = parseTime(updatedAt)
	g.TotalTasks = totalTasks
	g.DoneTasks = doneTasks
	return g, nil
}

// CreateGoal insere uma meta e devolve o ID.
func (s *Store) CreateGoal(ctx context.Context, g domain.Goal) (int64, error) {
	if strings.TrimSpace(g.Title) == "" {
		return 0, errors.New("título da meta vazio")
	}
	if g.Status == "" {
		g.Status = domain.GoalActive
	}
	now := time.Now()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO goals (title, description, target_date, status, created_at, updated_at)
		 VALUES (?,?,?,?,?,?)`,
		g.Title, g.Description, nullString(g.TargetDate), string(g.Status),
		timeText(now), timeText(now))
	if err != nil {
		return 0, fmt.Errorf("inserir meta: %w", err)
	}
	return res.LastInsertId()
}

// UpdateGoal atualiza os campos editáveis de uma meta.
func (s *Store) UpdateGoal(ctx context.Context, g domain.Goal) error {
	if g.ID == 0 {
		return errors.New("meta sem ID")
	}
	if strings.TrimSpace(g.Title) == "" {
		return errors.New("título da meta vazio")
	}
	if g.Status == "" {
		g.Status = domain.GoalActive
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE goals SET title = ?, description = ?, target_date = ?, status = ?, updated_at = ?
		 WHERE id = ?`,
		g.Title, g.Description, nullString(g.TargetDate), string(g.Status),
		timeText(time.Now()), g.ID)
	if err != nil {
		return fmt.Errorf("atualizar meta: %w", err)
	}
	return s.mustAffect(res, "meta")
}

// GetGoal busca uma meta com seus marcos.
func (s *Store) GetGoal(ctx context.Context, id int64) (domain.Goal, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+goalColumns+` FROM goals g WHERE g.id = ?`, id)
	g, err := scanGoal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Goal{}, ErrNotFound
	}
	if err != nil {
		return domain.Goal{}, fmt.Errorf("buscar meta: %w", err)
	}
	ms, err := s.ListMilestones(ctx, id)
	if err != nil {
		return domain.Goal{}, err
	}
	g.Milestones = ms
	return g, nil
}

// ListGoals devolve metas ordenadas (ativas primeiro).
func (s *Store) ListGoals(ctx context.Context, status domain.GoalStatus, limit int) ([]domain.Goal, error) {
	q := `SELECT ` + goalColumns + ` FROM goals g`
	var args []any
	if status != "" {
		q += ` WHERE g.status = ?`
		args = append(args, string(status))
	}
	q += ` ORDER BY CASE g.status WHEN 'active' THEN 0 WHEN 'done' THEN 1 ELSE 2 END,
		(g.target_date IS NULL), g.target_date, g.id`
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("listar metas: %w", err)
	}
	defer rows.Close()

	var out []domain.Goal
	for rows.Next() {
		g, err := scanGoal(rows)
		if err != nil {
			return nil, fmt.Errorf("ler meta: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// DeleteGoal remove uma meta (tarefas ficam sem meta, marcos somem em cascata).
func (s *Store) DeleteGoal(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM goals WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("remover meta: %w", err)
	}
	return s.mustAffect(res, "meta")
}

// CreateMilestone insere um marco em uma meta.
func (s *Store) CreateMilestone(ctx context.Context, m domain.Milestone) (int64, error) {
	if strings.TrimSpace(m.Title) == "" {
		return 0, errors.New("título do marco vazio")
	}
	if m.GoalID == 0 {
		return 0, errors.New("marco sem meta")
	}
	if m.Status == "" {
		m.Status = domain.StatusOpen
	}
	now := time.Now()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO milestones (goal_id, title, due_date, status, created_at, updated_at)
		 VALUES (?,?,?,?,?,?)`,
		m.GoalID, m.Title, nullString(m.DueDate), string(m.Status), timeText(now), timeText(now))
	if err != nil {
		return 0, fmt.Errorf("inserir marco: %w", err)
	}
	return res.LastInsertId()
}

// UpdateMilestone atualiza título, prazo e status de um marco.
func (s *Store) UpdateMilestone(ctx context.Context, m domain.Milestone) error {
	if m.ID == 0 {
		return errors.New("marco sem ID")
	}
	if m.Status == "" {
		m.Status = domain.StatusOpen
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE milestones SET title = ?, due_date = ?, status = ?, updated_at = ? WHERE id = ?`,
		m.Title, nullString(m.DueDate), string(m.Status), timeText(time.Now()), m.ID)
	if err != nil {
		return fmt.Errorf("atualizar marco: %w", err)
	}
	return s.mustAffect(res, "marco")
}

// ListMilestones lista os marcos de uma meta.
func (s *Store) ListMilestones(ctx context.Context, goalID int64) ([]domain.Milestone, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, goal_id, title, COALESCE(due_date, ''), status, created_at, updated_at
		 FROM milestones WHERE goal_id = ?
		 ORDER BY (due_date IS NULL), due_date, id`, goalID)
	if err != nil {
		return nil, fmt.Errorf("listar marcos: %w", err)
	}
	defer rows.Close()

	var out []domain.Milestone
	for rows.Next() {
		var (
			m         domain.Milestone
			createdAt string
			updatedAt string
		)
		if err := rows.Scan(&m.ID, &m.GoalID, &m.Title, &m.DueDate, &m.Status, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("ler marco: %w", err)
		}
		m.CreatedAt = parseTime(createdAt)
		m.UpdatedAt = parseTime(updatedAt)
		out = append(out, m)
	}
	return out, rows.Err()
}
