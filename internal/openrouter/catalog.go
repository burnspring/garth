package openrouter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Model is one model OpenRouter lists, priced per million tokens.
type Model struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Context           int64   `json:"context"`
	InputPerMTok      float64 `json:"input_per_mtok"`
	OutputPerMTok     float64 `json:"output_per_mtok"`
	CacheReadPerMTok  float64 `json:"cache_read_per_mtok"`
	CacheWritePerMTok float64 `json:"cache_write_per_mtok"`
	// Free models cost nothing and are rate-limited by OpenRouter.
	Free bool `json:"free"`
	// Tools: the model takes tool calls, which an agent needs.
	Tools bool `json:"tools"`
}

// Catalog reads OpenRouter's model list, kept for ten minutes.
type Catalog struct {
	key, base string
	client    *http.Client

	mu     sync.Mutex
	cached []Model
	at     time.Time
}

func NewCatalog(key, base string) *Catalog {
	if base == "" {
		base = DefaultURL
	}
	return &Catalog{key: key, base: strings.TrimRight(base, "/"), client: &http.Client{Timeout: 30 * time.Second}}
}

// perMTok turns OpenRouter's USD-per-token string into USD per million.
func perMTok(s string) float64 {
	f, _ := strconv.ParseFloat(s, 64)
	if f < 0 { // "-1": variable pricing; unknown
		return 0
	}
	return f * 1e6
}

// Models lists every chat model, sorted by name.
func (c *Catalog) Models(ctx context.Context) ([]Model, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cached != nil && time.Since(c.at) < 10*time.Minute {
		return c.cached, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("openrouter models: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openrouter models: %s", resp.Status)
	}
	var v struct {
		Data []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			ContextLength int64  `json:"context_length"`
			Pricing       struct {
				Prompt          string `json:"prompt"`
				Completion      string `json:"completion"`
				InputCacheRead  string `json:"input_cache_read"`
				InputCacheWrite string `json:"input_cache_write"`
			} `json:"pricing"`
			SupportedParameters []string `json:"supported_parameters"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return nil, fmt.Errorf("openrouter models: %w", err)
	}
	out := make([]Model, 0, len(v.Data))
	for _, d := range v.Data {
		m := Model{
			ID: d.ID, Name: d.Name, Context: d.ContextLength,
			InputPerMTok: perMTok(d.Pricing.Prompt), OutputPerMTok: perMTok(d.Pricing.Completion),
			CacheReadPerMTok: perMTok(d.Pricing.InputCacheRead), CacheWritePerMTok: perMTok(d.Pricing.InputCacheWrite),
		}
		m.Free = strings.HasSuffix(d.ID, ":free") || (m.InputPerMTok == 0 && m.OutputPerMTok == 0)
		for _, p := range d.SupportedParameters {
			m.Tools = m.Tools || p == "tools"
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	c.cached, c.at = out, time.Now()
	return out, nil
}

// ErrKeyRefused is a key OpenRouter doesn't accept.
var ErrKeyRefused = errors.New("OpenRouter doesn’t accept this key")

// CheckKey asks OpenRouter about the key itself (GET /key), which answers
// only for a key it accepts. It spends nothing.
func CheckKey(ctx context.Context, key, base string) error {
	if base == "" {
		base = DefaultURL
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/key", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("couldn’t reach OpenRouter: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrKeyRefused
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("OpenRouter answered %s", resp.Status)
	}
	return nil
}
