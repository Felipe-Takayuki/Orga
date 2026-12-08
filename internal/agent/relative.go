package agent

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"agente-tarefas/internal/domain"
)

// resolveDueDate aceita datas relativas em português além dos formatos
// suportados por domain.NormalizeDate. Serve de rede de segurança para
// modelos que devolvem "hoje" ou "amanhã" em vez de AAAA-MM-DD.
func (a *Agent) resolveDueDate(s string) (string, error) {
	if d, ok := relativeDate(s, a.now().In(a.loc)); ok {
		return d, nil
	}
	return domain.NormalizeDate(s)
}

// relativeDate devolve a data ISO de uma expressão relativa presente no
// texto. Datas explícitas (AAAA-MM-DD ou DD/MM/AAAA) não são tratadas aqui.
func relativeDate(text string, now time.Time) (string, bool) {
	l := strings.ToLower(text)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	switch {
	case strings.Contains(l, "depois de amanhã"), strings.Contains(l, "depois de amanha"):
		return day.AddDate(0, 0, 2).Format(domain.DateLayout), true
	case strings.Contains(l, "amanhã"), strings.Contains(l, "amanha"):
		return day.AddDate(0, 0, 1).Format(domain.DateLayout), true
	case strings.Contains(l, "hoje"):
		return day.Format(domain.DateLayout), true
	}

	for _, w := range weekdayRoots {
		if strings.Contains(l, w.prefix) {
			off := (int(w.day) - int(day.Weekday()) + 7) % 7
			return day.AddDate(0, 0, off).Format(domain.DateLayout), true
		}
	}
	return "", false
}

type weekdayRoot struct {
	prefix string
	day    time.Weekday
}

// weekdayRoots cobre as formas com e sem acento usadas pelo usuário.
var weekdayRoots = []weekdayRoot{
	{"domingo", time.Sunday},
	{"segunda", time.Monday},
	{"terça", time.Tuesday},
	{"terca", time.Tuesday},
	{"quarta", time.Wednesday},
	{"quinta", time.Thursday},
	{"sexta", time.Friday},
	{"sábado", time.Saturday},
	{"sabado", time.Saturday},
}

var createVerbs = map[string]bool{
	"fazer": true, "faz": true, "fazê": true,
	"anotar": true, "anota": true,
	"criar": true, "cria": true,
	"adicionar": true, "adiciona": true,
	"marcar": true, "marca": true,
	"agendar": true, "agenda": true,
	"lembrar": true, "lembra": true, "lembrar-me": true,
	"colocar": true, "coloca": true,
	"incluir": true, "inclui": true,
	"registrar": true, "registra": true,
}

// looksLikeCreateRequest identifica pedidos de criação de tarefa. Exige um
// verbo de criação, para não confundir perguntas como "qual tarefa faço hoje?"
// com um pedido de criação.
func looksLikeCreateRequest(text string) bool {
	fields := requestFields(text)
	if len(fields) == 0 {
		return false
	}
	if createVerbs[fields[0]] {
		return !vagueTitleFields(fields[1:])
	}
	hasTaskWord, hasVerb := false, false
	for _, w := range fields {
		if w == "tarefa" {
			hasTaskWord = true
		}
		if createVerbs[w] {
			hasVerb = true
		}
	}
	return hasTaskWord && hasVerb && !vagueTitleFields(fields)
}

var questionWords = map[string]bool{
	"que": true, "quando": true, "como": true, "onde": true, "quem": true,
	"qual": true, "quais": true, "quanto": true, "quantos": true, "quantas": true,
}

// vagueTitleFields detecta pedidos sem objeto concreto ("fazer o que hoje?"),
// que não devem virar tarefa pela via determinística.
func vagueTitleFields(fields []string) bool {
	i := 0
	for i < len(fields) {
		switch fields[i] {
		case "o", "a", "os", "as", "um", "uma", "de", "do", "da":
			i++
			continue
		}
		break
	}
	if i >= len(fields) {
		return true
	}
	return questionWords[fields[i]]
}

func requestFields(text string) []string {
	l := strings.ToLower(strings.TrimSpace(text))
	fields := strings.FieldsFunc(l, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for i, w := range fields {
		fields[i] = strings.TrimRight(w, ".,;:!?")
	}
	return fields
}

var timeCueRe = regexp.MustCompile(`(?i)\b(\d{1,2})(?::(\d{2})|h(\d{2})?)\b`)

// hasTimeCue informa se o texto menciona um horário ("15h", "às 09:30").
func hasTimeCue(text string) bool {
	return timeCueRe.MatchString(text)
}

// timeFromRequest extrai um horário do texto e normaliza para HH:MM. Usa a
// última ocorrência, que costuma ser a que o usuário quis informar.
func timeFromRequest(text string) (string, bool) {
	matches := timeCueRe.FindAllStringSubmatch(text, -1)
	for i := len(matches) - 1; i >= 0; i-- {
		hour, err := strconv.Atoi(matches[i][1])
		if err != nil {
			continue
		}
		minute := 0
		switch {
		case matches[i][2] != "":
			minute, _ = strconv.Atoi(matches[i][2])
		case matches[i][3] != "":
			minute, _ = strconv.Atoi(matches[i][3])
		}
		if hour > 23 || minute > 59 {
			continue
		}
		return fmt.Sprintf("%02d:%02d", hour, minute), true
	}
	return "", false
}

var dueClarifyCues = []string{
	"que dia", "qual dia", "quando", "que horas", "qual horário", "qual horario",
	"horário", "horario", "data", "prazo",
}

// asksToClarifyDue detecta respostas que pedem data/horário em vez de agir.
func asksToClarifyDue(reply string) bool {
	l := strings.ToLower(reply)
	if !strings.Contains(l, "?") {
		return false
	}
	for _, cue := range dueClarifyCues {
		if strings.Contains(l, cue) {
			return true
		}
	}
	return false
}

var (
	trailingTemporalRe = regexp.MustCompile(`(?i)\s+(hoje|amanhã|amanha|depois de amanhã|depois de amanha)(\s*[.!?])?$`)
	trailingWeekdayRe  = regexp.MustCompile(`(?i)\s+(?:(?:na|nesta|neste|essa|esta)\s+)?(?:domingo|segunda(?:-feira)?|terça(?:-feira)?|terca(?:-feira)?|quarta(?:-feira)?|quinta(?:-feira)?|sexta(?:-feira)?|sábado|sabado)(?:\s+que\s+vem)?(\s*[.!?])?$`)
	trailingTimeRe     = regexp.MustCompile(`(?i)\s+(?:(?:às|as|para as|para às|por volta das)\s+)?\d{1,2}(?::\d{2}|h(?:\d{2})?)(\s*[.!?])?$`)
	leadingFillersRe   = regexp.MustCompile(`(?i)^(?:fazer|faz|fazê|anotar|anota|criar|cria|adicionar|adiciona|marcar|marca|agendar|agenda|lembrar|lembra|colocar|coloca|incluir|inclui|registrar|registra)\s+`)
	leadingTaskWordRe  = regexp.MustCompile(`(?i)^(?:a\s+|uma\s+)?tarefas?\s+(?:de\s+|do\s+|da\s+)?`)
)

// titleFromRequest extrai um título plausível do pedido, removendo o verbo
// inicial e as marcas de data/hora. Usado só no fallback determinístico.
func titleFromRequest(text string) string {
	s := strings.TrimSpace(text)
	for i := 0; i < 4; i++ {
		before := s
		s = trailingTemporalRe.ReplaceAllString(s, "")
		s = trailingWeekdayRe.ReplaceAllString(s, "")
		s = trailingTimeRe.ReplaceAllString(s, "")
		if s == before {
			break
		}
	}
	s = leadingFillersRe.ReplaceAllString(s, "")
	s = leadingTaskWordRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(strings.Trim(s, " .,;:!?\"'"))
	if s == "" || strings.EqualFold(s, "tarefa") || strings.EqualFold(s, "tarefas") {
		return ""
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}
