package agent

import (
	"testing"
	"time"
)

func testClock() time.Time {
	return time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC) // terça-feira
}

func TestRelativeDate(t *testing.T) {
	t.Parallel()
	now := testClock()
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"fazer tarefa kumon hoje", "2026-12-08", true},
		{"HOJE", "2026-12-08", true},
		{"amanhã", "2026-12-09", true},
		{"amanha", "2026-12-09", true},
		// "depois de amanhã" contém "amanhã": precisa ser checado antes.
		{"depois de amanhã", "2026-12-10", true},
		{"reunião na sexta-feira", "2026-12-11", true},
		{"segunda que vem", "2026-12-14", true},
		{"domingo", "2026-12-13", true},
		{"terça-feira", "2026-12-08", true},
		{"sem data nenhuma", "", false},
	}
	for _, tc := range cases {
		got, ok := relativeDate(tc.in, now)
		if ok != tc.ok || got != tc.want {
			t.Errorf("relativeDate(%q) = (%q, %v), queria (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestResolveDueDate(t *testing.T) {
	t.Parallel()
	a := &Agent{loc: time.UTC, now: testClock}
	cases := map[string]string{
		"hoje":       "2026-12-08",
		"amanhã":     "2026-12-09",
		"2026-12-25": "2026-12-25",
		"25/12/2026": "2026-12-25",
	}
	for in, want := range cases {
		got, err := a.resolveDueDate(in)
		if err != nil {
			t.Errorf("resolveDueDate(%q): %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("resolveDueDate(%q) = %q, queria %q", in, got, want)
		}
	}
	if _, err := a.resolveDueDate("data inventada"); err == nil {
		t.Error("esperava erro para data inválida")
	}
}

func TestLooksLikeCreateRequest(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		"fazer tarefa kumon hoje":      true,
		"criar tarefa comprar pão":     true,
		"anota reunião amanhã":         true,
		"marca dentista amanhã às 15h": true,
		"o que tenho hoje?":            false,
		"qual tarefa faço hoje?":       false,
		"fazer o que hoje?":            false,
		"fazer":                        false,
		"oi":                           false,
	}
	for in, want := range cases {
		if got := looksLikeCreateRequest(in); got != want {
			t.Errorf("looksLikeCreateRequest(%q) = %v, queria %v", in, got, want)
		}
	}
}

func TestHasTimeCue(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		"marca dentista amanhã às 15h": true,
		"reunião às 09:30":             true,
		"comprar pão amanhã":           false,
		"tarefa em 2026-12-08":         false,
	}
	for in, want := range cases {
		if got := hasTimeCue(in); got != want {
			t.Errorf("hasTimeCue(%q) = %v, queria %v", in, got, want)
		}
	}
}

func TestAsksToClarifyDue(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		"Para que dia e horário?":      true,
		"Qual o horário da tarefa?":    true,
		"Criei a tarefa para hoje.":    false,
		"Tudo certo por aqui.":         false,
		"Você quer criar essa tarefa?": false,
	}
	for in, want := range cases {
		if got := asksToClarifyDue(in); got != want {
			t.Errorf("asksToClarifyDue(%q) = %v, queria %v", in, got, want)
		}
	}
}

func TestTimeFromRequest(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"marca dentista amanhã às 15h", "15:00", true},
		{"reunião às 09:30", "09:30", true},
		{"academia 6h30", "06:30", true},
		{"comprar pão amanhã", "", false},
		{"tarefa em 2026-12-08", "", false},
		{"às 25h", "", false},
	}
	for _, tc := range cases {
		got, ok := timeFromRequest(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("timeFromRequest(%q) = (%q, %v), queria (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestTitleFromRequest(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"fazer tarefa kumon hoje":      "Kumon",
		"criar tarefa comprar pão":     "Comprar pão",
		"marca dentista amanhã às 15h": "Dentista",
		"anota reunião na sexta":       "Reunião",
		"criar tarefa":                 "",
	}
	for in, want := range cases {
		if got := titleFromRequest(in); got != want {
			t.Errorf("titleFromRequest(%q) = %q, queria %q", in, got, want)
		}
	}
}
