package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ChatMessage é uma mensagem no formato aceito pelo OpenRouter.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Client fala com a API compatível com OpenRouter e escolhe modelos gratuitos.
type Client struct {
	apiKey   string
	baseURL  string
	override []string
	http     *http.Client
	log      *slog.Logger

	mu       sync.Mutex
	cached   []string
	cachedAt time.Time
}

const (
	discoveryTTL = 6 * time.Hour
	maxModels    = 8
)

// NewClient cria um cliente. Quando models é vazio, a lista é descoberta em
// runtime consultando /models e mantendo apenas modelos gratuitos.
func NewClient(apiKey, baseURL string, models []string, log *slog.Logger) *Client {
	if log == nil {
		log = slog.Default()
	}
	return &Client{
		apiKey:   apiKey,
		baseURL:  strings.TrimRight(baseURL, "/"),
		override: models,
		http:     &http.Client{Timeout: 60 * time.Second},
		log:      log,
	}
}

// Chat envia mensagens e devolve o conteúdo textual da primeira resposta
// válida, percorrendo a cadeia de modelos em caso de falha.
func (c *Client) Chat(ctx context.Context, messages []ChatMessage) (string, error) {
	if c.apiKey == "" {
		return "", fmt.Errorf("OPENROUTER_API_KEY não configurada")
	}
	models, err := c.models(ctx)
	if err != nil {
		return "", err
	}

	var lastErr error
	for _, model := range models {
		content, err := c.complete(ctx, model, messages)
		if err == nil && strings.TrimSpace(content) != "" {
			return content, nil
		}
		if err == nil {
			err = fmt.Errorf("resposta vazia")
		}
		lastErr = fmt.Errorf("%s: %w", model, err)
		c.log.Warn("modelo falhou", "model", model, "erro", err)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	if lastErr == nil {
		return "", fmt.Errorf("nenhum modelo disponível")
	}
	return "", fmt.Errorf("todos os modelos falharam: %w", lastErr)
}

func (c *Client) complete(ctx context.Context, model string, messages []ChatMessage) (string, error) {
	body, err := json.Marshal(chatRequest{
		Model:    model,
		Messages: messages,
		// Baixa temperatura: o formato JSON importa mais que criatividade.
		Temperature: 0.2,
		MaxTokens:   2500,
	})
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("HTTP-Referer", "https://github.com/Felipe-Takayuki/agente-tarefas")
	req.Header.Set("X-Title", "Orga")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, shortBody(raw))
	}

	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("resposta ilegível: %w", err)
	}
	if out.Error != nil && out.Error.Message != "" {
		return "", fmt.Errorf("API: %s", out.Error.Message)
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("sem escolhas na resposta")
	}
	return out.Choices[0].Message.Content, nil
}

// models devolve a cadeia de modelos, com cache para não consultar a API a
// cada mensagem.
func (c *Client) models(ctx context.Context) ([]string, error) {
	if len(c.override) > 0 {
		return c.override, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cached) > 0 && time.Since(c.cachedAt) < discoveryTTL {
		return c.cached, nil
	}

	models, err := c.discover(ctx)
	if err != nil {
		if len(c.cached) > 0 {
			c.log.Warn("descoberta de modelos falhou; usando cache", "erro", err)
			return c.cached, nil
		}
		return nil, err
	}
	c.cached = models
	c.cachedAt = time.Now()
	return models, nil
}

func (c *Client) discover(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("consultar modelos: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("listar modelos: HTTP %d", resp.StatusCode)
	}

	var out modelsResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("modelos ilegíveis: %w", err)
	}

	var free []string
	for _, m := range out.Data {
		if isFree(m.Pricing.Prompt) && isFree(m.Pricing.Completion) && m.ID != "" {
			free = append(free, m.ID)
		}
	}
	if len(free) == 0 {
		return nil, fmt.Errorf("nenhum modelo gratuito disponível no OpenRouter")
	}
	sort.Strings(free)
	if len(free) > maxModels {
		free = free[:maxModels]
	}
	c.log.Info("modelos gratuitos descobertos", "quantidade", len(free), "modelos", free)
	return free, nil
}

// isFree aceita "0", "0.0", "0.00", "-0" e variações com espaços.
func isFree(v string) bool {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	return err == nil && f == 0
}

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []ChatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
	MaxTokens   int           `json:"max_tokens"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type modelsResponse struct {
	Data []struct {
		ID      string `json:"id"`
		Pricing struct {
			Prompt     string `json:"prompt"`
			Completion string `json:"completion"`
		} `json:"pricing"`
	} `json:"data"`
}

func shortBody(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
