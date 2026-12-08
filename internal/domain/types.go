// Package domain contém os tipos centrais e as regras de validação do
// organizador de tarefas e metas. Nada aqui depende de banco, Telegram ou LLM.
package domain

import (
	"fmt"
	"strings"
	"time"
)

const (
	// DateLayout é o formato usado para datas sem horário (ISO 8601).
	DateLayout = "2006-01-02"
	// TimeLayout é o formato usado para horários locais.
	TimeLayout = "15:04"
)

// Priority representa a prioridade de uma tarefa (1 = alta, 3 = baixa).
type Priority int

const (
	PriorityHigh   Priority = 1
	PriorityMedium Priority = 2
	PriorityLow    Priority = 3
)

// ParsePriority aceita tanto rótulos em português/inglês quanto números.
func ParsePriority(s string) (Priority, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "media", "média", "medium", "normal", "2":
		return PriorityMedium, nil
	case "alta", "high", "urgente", "1":
		return PriorityHigh, nil
	case "baixa", "low", "3":
		return PriorityLow, nil
	}
	return 0, fmt.Errorf("prioridade inválida: %q", s)
}

func (p Priority) Valid() bool { return p >= PriorityHigh && p <= PriorityLow }

func (p Priority) Label() string {
	switch p {
	case PriorityHigh:
		return "alta"
	case PriorityLow:
		return "baixa"
	default:
		return "média"
	}
}

// Status é o estado de uma tarefa ou marco.
type Status string

const (
	StatusOpen      Status = "open"
	StatusDone      Status = "done"
	StatusCancelled Status = "cancelled"
)

func ParseStatus(s string) (Status, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "open", "aberta", "aberto", "pendente":
		return StatusOpen, nil
	case "done", "concluida", "concluída", "feita", "feito":
		return StatusDone, nil
	case "cancelled", "canceled", "cancelada", "cancelado":
		return StatusCancelled, nil
	}
	return "", fmt.Errorf("status inválido: %q", s)
}

// GoalStatus é o estado de uma meta.
type GoalStatus string

const (
	GoalActive   GoalStatus = "active"
	GoalDone     GoalStatus = "done"
	GoalArchived GoalStatus = "archived"
)

func ParseGoalStatus(s string) (GoalStatus, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "active", "ativa", "ativo", "em andamento":
		return GoalActive, nil
	case "done", "concluida", "concluída", "concluida ", "alcançada":
		return GoalDone, nil
	case "archived", "arquivada", "arquivado":
		return GoalArchived, nil
	}
	return "", fmt.Errorf("status de meta inválido: %q", s)
}

// Task é uma tarefa acionável.
type Task struct {
	ID           int64
	Title        string
	Notes        string
	GoalID       *int64
	GoalTitle    string
	Priority     Priority
	Status       Status
	DueDate      string // YYYY-MM-DD ou ""
	DueTime      string // HH:MM ou ""
	RemindAt     *time.Time
	ReminderSent bool
	EstimateMin  int
	CreatedAt    time.Time
	UpdatedAt    time.Time
	CompletedAt  *time.Time
}

// Goal é uma meta de médio/longo prazo.
type Goal struct {
	ID          int64
	Title       string
	Description string
	TargetDate  string
	Status      GoalStatus
	CreatedAt   time.Time
	UpdatedAt   time.Time
	TotalTasks  int
	DoneTasks   int
	Milestones  []Milestone
}

// Milestone é um marco intermediário de uma meta.
type Milestone struct {
	ID        int64
	GoalID    int64
	Title     string
	DueDate   string
	Status    Status
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ProgressPercent retorna o percentual concluído (0 quando não há tarefas).
func (g Goal) ProgressPercent() int {
	if g.TotalTasks == 0 {
		return 0
	}
	return g.DoneTasks * 100 / g.TotalTasks
}

// CleanTitle normaliza e valida um título.
func CleanTitle(s string) (string, error) {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if s == "" {
		return "", fmt.Errorf("título vazio")
	}
	if len([]rune(s)) > 200 {
		r := []rune(s)
		s = string(r[:200])
	}
	return s, nil
}

// ValidDate informa se s é uma data vazia ou uma data ISO válida.
func ValidDate(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	_, err := time.Parse(DateLayout, s)
	return err == nil
}

// NormalizeDate valida e normaliza uma data. Aceita vazio, ISO e DD/MM/AAAA.
func NormalizeDate(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if _, err := time.Parse(DateLayout, s); err == nil {
		return s, nil
	}
	if t, err := time.Parse("02/01/2006", s); err == nil {
		return t.Format(DateLayout), nil
	}
	if t, err := time.Parse("02/01/06", s); err == nil {
		return t.Format(DateLayout), nil
	}
	return "", fmt.Errorf("data inválida: %q (use AAAA-MM-DD)", s)
}

// ValidTime informa se s é um horário vazio ou HH:MM válido.
func ValidTime(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	_, err := time.Parse(TimeLayout, s)
	return err == nil
}

// RemindAt converte data + hora locais em um instante UTC para o lembrete.
// Retorna nil quando não há horário definido.
func RemindAt(dueDate, dueTime string, loc *time.Location) (*time.Time, error) {
	if strings.TrimSpace(dueDate) == "" || strings.TrimSpace(dueTime) == "" {
		return nil, nil
	}
	d, err := time.ParseInLocation(DateLayout+" "+TimeLayout, dueDate+" "+dueTime, loc)
	if err != nil {
		return nil, fmt.Errorf("data/hora de lembrete inválida: %w", err)
	}
	u := d.UTC()
	return &u, nil
}

// DateBR formata uma data ISO como DD/MM/AAAA.
func DateBR(s string) string {
	t, err := time.Parse(DateLayout, s)
	if err != nil {
		return s
	}
	return t.Format("02/01/2006")
}

// DueLabel devolve um rótulo humano para o prazo ("hoje", "amanhã",
// "atrasada há 2 dia(s)", "11/12").
func DueLabel(due string, now time.Time) string {
	if strings.TrimSpace(due) == "" {
		return "sem prazo"
	}
	d, err := time.ParseInLocation(DateLayout, due, now.Location())
	if err != nil {
		return due
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	diff := int(d.Sub(today).Hours() / 24)
	switch {
	case diff < 0:
		return fmt.Sprintf("atrasada há %d dia(s)", -diff)
	case diff == 0:
		return "hoje"
	case diff == 1:
		return "amanhã"
	default:
		return d.Format("02/01")
	}
}

// ParseLocalDate interpreta uma data ISO no fuso informado.
func ParseLocalDate(s string, loc *time.Location) (time.Time, error) {
	return time.ParseInLocation(DateLayout, s, loc)
}
