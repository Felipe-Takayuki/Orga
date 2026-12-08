package telegram

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot/models"

	"agente-tarefas/internal/domain"
)

const maxMessageRunes = 4000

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

// renderDay monta o resumo de hoje com as atrasadas.
func renderDay(now time.Time, today, overdue []domain.Task) string {
	var b strings.Builder
	fmt.Fprintf(&b, "📅 Hoje, %s (%s)\n", now.Format("02/01"), weekdayPT(now.Weekday()))

	if len(overdue) > 0 {
		fmt.Fprintf(&b, "\n⚠️ Atrasadas (%d)\n", len(overdue))
		for _, t := range overdue {
			b.WriteString(taskLine(t, true))
			b.WriteByte('\n')
		}
	}

	if len(today) > 0 {
		fmt.Fprintf(&b, "\n🗓 Para hoje (%d)\n", len(today))
		for _, t := range today {
			b.WriteString(taskLine(t, false))
			b.WriteByte('\n')
		}
	}

	if len(today) == 0 && len(overdue) == 0 {
		b.WriteString("\nNada para hoje. 🎉 Aproveite ou crie algo com /nova.\n")
	} else if len(today) == 0 {
		b.WriteString("\nNada mais marcado para hoje.\n")
	}

	b.WriteString("\nUse os botões abaixo para concluir ou adiar.")
	return strings.TrimRight(b.String(), "\n")
}

// taskLine descreve uma tarefa em uma linha.
func taskLine(t domain.Task, withOverdueLabel bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "• #%d %s", t.ID, t.Title)

	var tags []string
	if t.DueTime != "" {
		tags = append(tags, t.DueTime)
	}
	if t.Priority == domain.PriorityHigh {
		tags = append(tags, "alta")
	} else if t.Priority == domain.PriorityLow {
		tags = append(tags, "baixa")
	}
	if t.GoalTitle != "" {
		tags = append(tags, "meta: "+t.GoalTitle)
	}
	if withOverdueLabel && t.DueDate != "" {
		tags = append(tags, domain.DueLabel(t.DueDate, time.Now()))
	}
	if len(tags) > 0 {
		b.WriteString(" — " + strings.Join(tags, ", "))
	}
	return b.String()
}

// renderGoals descreve as metas ativas com progresso e próximos marcos.
func renderGoals(goals []domain.Goal) string {
	if len(goals) == 0 {
		return "🎯 Nenhuma meta ativa ainda.\n\nCrie uma falando comigo, por exemplo:\n\"quero correr 5 km até o fim do mês\"."
	}

	var b strings.Builder
	fmt.Fprintf(&b, "🎯 Metas ativas (%d)\n", len(goals))
	for _, g := range goals {
		pct := g.ProgressPercent()
		fmt.Fprintf(&b, "\n#%d %s\n%s %d%% (%d/%d tarefas)", g.ID, g.Title, progressBar(pct, 10), pct, g.DoneTasks, g.TotalTasks)
		if g.TargetDate != "" {
			fmt.Fprintf(&b, " — prazo %s", domain.DateBR(g.TargetDate))
		}
		b.WriteByte('\n')

		shown := 0
		for _, m := range g.Milestones {
			if m.Status != domain.StatusOpen {
				continue
			}
			if shown == 3 {
				b.WriteString("   …\n")
				break
			}
			line := "   • " + m.Title
			if m.DueDate != "" {
				line += " — " + domain.DateBR(m.DueDate)
			}
			b.WriteString(line + "\n")
			shown++
		}
	}

	return strings.TrimRight(b.String(), "\n")
}

// progressBar desenha uma barra de progresso textual.
func progressBar(pct, width int) string {
	if width <= 0 {
		width = 10
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := pct * width / 100
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

// taskKeyboard monta os botões de concluir/adiar para as tarefas informadas.
func taskKeyboard(tasks []domain.Task) *models.InlineKeyboardMarkup {
	rows := make([][]models.InlineKeyboardButton, 0, len(tasks))
	for i, t := range tasks {
		if i == 8 {
			break
		}
		rows = append(rows, []models.InlineKeyboardButton{
			{Text: fmt.Sprintf("✅ #%d", t.ID), CallbackData: fmt.Sprintf("done:%d", t.ID)},
			{Text: fmt.Sprintf("⏰ #%d +1d", t.ID), CallbackData: fmt.Sprintf("snz:%d:1", t.ID)},
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}

// chunkText divide textos longos respeitando o limite do Telegram.
func chunkText(s string, limit int) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if limit <= 0 {
		limit = maxMessageRunes
	}

	var out []string
	runes := []rune(s)
	for len(runes) > limit {
		cut := limit
		for cut > 0 && runes[cut] != '\n' && runes[cut] != ' ' {
			cut--
		}
		if cut == 0 {
			cut = limit
		}
		out = append(out, strings.TrimSpace(string(runes[:cut])))
		runes = []rune(strings.TrimLeft(string(runes[cut:]), " \n"))
	}
	if len(runes) > 0 {
		out = append(out, string(runes))
	}
	return out
}

// parseCallbackData valida os dados de um botão inline.
func parseCallbackData(data string) (kind string, id int64, days int, err error) {
	parts := strings.Split(data, ":")
	switch parts[0] {
	case "done":
		if len(parts) != 2 {
			return "", 0, 0, fmt.Errorf("dados de conclusão inválidos")
		}
		id, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil || id <= 0 {
			return "", 0, 0, fmt.Errorf("id inválido")
		}
		return "done", id, 0, nil
	case "snz":
		if len(parts) != 3 {
			return "", 0, 0, fmt.Errorf("dados de adiamento inválidos")
		}
		id, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil || id <= 0 {
			return "", 0, 0, fmt.Errorf("id inválido")
		}
		d, err := strconv.Atoi(parts[2])
		if err != nil || d < 1 || d > 30 {
			return "", 0, 0, fmt.Errorf("dias inválidos")
		}
		return "snz", id, d, nil
	default:
		return "", 0, 0, fmt.Errorf("ação desconhecida")
	}
}

// commandArgs devolve o texto após o primeiro campo (o comando).
func commandArgs(text string) string {
	fields := strings.Fields(text)
	if len(fields) <= 1 {
		return ""
	}
	return strings.Join(fields[1:], " ")
}
