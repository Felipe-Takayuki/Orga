package agent

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// flexInt64 aceita números, strings numéricas e floats vindos do LLM.
type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(b []byte) error {
	v, err := parseFlexInt(b)
	if err != nil {
		return err
	}
	*f = flexInt64(v)
	return nil
}

// flexInt é a versão usada em campos pequenos (limites, estimativas).
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	v, err := parseFlexInt(b)
	if err != nil {
		return err
	}
	*f = flexInt(v)
	return nil
}

func parseFlexInt(b []byte) (int64, error) {
	raw := strings.TrimSpace(string(b))
	if raw == "" || raw == "null" {
		return 0, nil
	}
	if strings.HasPrefix(raw, `"`) {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return 0, err
		}
		raw = strings.TrimSpace(s)
		if raw == "" {
			return 0, nil
		}
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return n, nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("número inválido: %q", raw)
	}
	return int64(f), nil
}

// extractJSONObject retira cercas Markdown e devolve o primeiro objeto JSON
// completo encontrado no texto, respeitando strings e escapes.
func extractJSONObject(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "\ufeff")

	// Remove cercas ```json ... ``` quando a resposta inteira vem cercada.
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}

	start := strings.IndexByte(s, '{')
	if start < 0 {
		return "", fmt.Errorf("nenhum objeto JSON na resposta")
	}

	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1], nil
			}
		}
	}

	// Objeto truncado: tenta até o último fechamento disponível.
	if end := strings.LastIndexByte(s, '}'); end > start {
		return s[start : end+1], nil
	}
	return "", fmt.Errorf("objeto JSON incompleto")
}

// parseResponse interpreta a resposta do modelo.
func parseResponse(raw string) (Response, error) {
	obj, err := extractJSONObject(raw)
	if err != nil {
		return Response{}, err
	}
	var r Response
	if err := json.Unmarshal([]byte(obj), &r); err != nil {
		return Response{}, fmt.Errorf("JSON inválido: %w", err)
	}
	r.Reply = strings.TrimSpace(r.Reply)
	if r.Reply == "" && len(r.Actions) == 0 {
		return Response{}, fmt.Errorf("resposta sem reply e sem ações")
	}
	return r, nil
}

// sanitizeReply limpa sobras de JSON/markdown e garante resposta em linguagem
// natural, nunca expondo JSON bruto ou truncado ao usuário.
func sanitizeReply(s string) string {
	for i := 0; i < 3; i++ {
		s = stripCodeFence(strings.TrimSpace(strings.TrimPrefix(s, "\ufeff")))
		if s == "" {
			return ""
		}

		if r, err := parseResponse(s); err == nil {
			if len(r.Actions) > 0 || r.Reply == "" {
				return ""
			}
			s = r.Reply
			continue
		}

		if looksLikeJSONPayload(s) {
			if safe := extractSafeChatReply(s); safe != "" {
				s = safe
				continue
			}
			return ""
		}
		break
	}

	if len([]rune(s)) > 1200 {
		r := []rune(s)
		s = string(r[:1200]) + "…"
	}
	return s
}

func stripCodeFence(s string) string {
	if !strings.HasPrefix(s, "```") {
		return s
	}
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		s = s[nl+1:]
	} else {
		return ""
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	return strings.TrimSpace(s)
}

func looksLikeJSONPayload(s string) bool {
	if strings.HasPrefix(s, "{") {
		return true
	}
	if strings.HasPrefix(s, "[") {
		rest := strings.TrimSpace(s[1:])
		if rest == "" || strings.HasPrefix(rest, "{") || strings.HasPrefix(rest, `"`) || strings.HasPrefix(rest, "]") {
			return true
		}
	}
	return findJSONKeyValue(s, "reply") >= 0 ||
		findJSONKeyValue(s, "actions") >= 0 ||
		findJSONKeyValue(s, "type") >= 0
}

// extractSafeChatReply só resgata o campo "reply" de um JSON quebrado quando
// fica claro que "actions" está vazio (sem mutações pendentes ou descartadas).
func extractSafeChatReply(s string) string {
	actionsIdx := findJSONKeyValue(s, "actions")
	if actionsIdx < 0 {
		return ""
	}
	restActions := strings.TrimSpace(s[actionsIdx:])
	if !strings.HasPrefix(restActions, "[") {
		return ""
	}
	afterBracket := strings.TrimSpace(restActions[1:])
	if afterBracket != "" && !strings.HasPrefix(afterBracket, "]") {
		return ""
	}

	replyIdx := findJSONKeyValue(s, "reply")
	if replyIdx < 0 {
		return ""
	}
	var reply string
	if err := json.NewDecoder(strings.NewReader(s[replyIdx:])).Decode(&reply); err != nil {
		return ""
	}
	return strings.TrimSpace(reply)
}

// findJSONKeyValue localiza `"key":` e retorna o índice do início do valor.
func findJSONKeyValue(s, key string) int {
	token := `"` + key + `"`
	offset := 0
	for {
		idx := strings.Index(s[offset:], token)
		if idx < 0 {
			return -1
		}
		after := offset + idx + len(token)
		trimmed := strings.TrimLeft(s[after:], " \t\r\n")
		if strings.HasPrefix(trimmed, ":") {
			colonPos := len(s) - len(trimmed) + 1
			val := strings.TrimLeft(s[colonPos:], " \t\r\n")
			return len(s) - len(val)
		}
		offset = after
	}
}
