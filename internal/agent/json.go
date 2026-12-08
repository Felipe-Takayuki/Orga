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

// sanitizeReply limpa sobras de JSON/markdown e limita o tamanho.
func sanitizeReply(s string) string {
	s = strings.TrimSpace(s)
	// Se ainda for um objeto JSON, prefere o campo reply a despejar o JSON.
	if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "```") {
		if r, err := parseResponse(s); err == nil && r.Reply != "" {
			s = r.Reply
		}
	}
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
		s = strings.TrimSpace(s)
	}
	if len([]rune(s)) > 1200 {
		r := []rune(s)
		s = string(r[:1200]) + "…"
	}
	return s
}
