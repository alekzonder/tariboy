package aiproxy

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	priceURL      = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"
	priceLimit    = 8 << 20
	priceInterval = 24 * time.Hour
)

// USD per million tokens, equivalently microdollars per token.
type price struct{ input, output, read, write float64 }
type priceTable map[string]price

var fallbackPrices = priceTable{
	"claude-opus-4-8":   {5, 25, .5, 6.25},
	"claude-sonnet-4-6": {3, 15, .30, 3.75},
	"claude-haiku-4-5":  {1, 5, .10, 1.25},
	"gpt-4o":            {2.5, 10, 1.25, 0},
}

func (p *Proxy) costMicros(model string, c counts) (float64, bool) {
	table := p.prices.Load()
	if table == nil {
		return float64(c.in)*p.cfg.InputPerMillion + float64(c.out)*p.cfg.OutputPerMillion, true
	}
	rate, ok := (*table)[model]
	if !ok {
		rate, ok = fallbackPrices[model]
	}
	return float64(max(c.in-c.included, 0))*rate.input + float64(c.out)*rate.output +
		float64(c.cacheRead)*rate.read + float64(c.cacheWrite)*rate.write, ok
}

func (p *Proxy) startPricing(ctx context.Context, path string, transport http.RoundTripper) {
	p.prices.Store(&fallbackPrices)
	var delay time.Duration
	if f, err := private(nil, path, unix.O_RDONLY); err == nil {
		defer f.Close()
		if _, prices := readPrices(f); prices != nil {
			p.prices.Store(&prices)
			if st, err := f.Stat(); err == nil {
				delay = min(priceInterval, time.Until(st.ModTime().Add(priceInterval)))
			}
		}
	}
	if p.cfg.RefreshPrices {
		p.priceRefresh.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
					p.refreshPrices(ctx, path, transport)
					delay = priceInterval
				}
			}
		})
	}
}

// A failed download or publication leaves the last validated generation intact.
func (p *Proxy) refreshPrices(ctx context.Context, path string, transport http.RoundTripper) {
	client := http.Client{Timeout: 10 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, priceURL, nil)
	if err != nil {
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	data, prices := readPrices(resp.Body)
	if prices == nil || ctx.Err() != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".litellm-*")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if tmp.Close() != nil || err != nil || os.Rename(tmp.Name(), path) != nil {
		return
	}
	p.prices.Store(&prices)
}

type catalogRate struct {
	Input   *float64 `json:"input_cost_per_token"`
	Output  *float64 `json:"output_cost_per_token"`
	Read    *float64 `json:"cache_read_input_token_cost"`
	Write   *float64 `json:"cache_creation_input_token_cost"`
	Aliases []string `json:"aliases"`
}

func readPrices(r io.Reader) ([]byte, priceTable) {
	data, err := io.ReadAll(io.LimitReader(r, priceLimit+1))
	var entries map[string]catalogRate
	if err != nil || len(data) > priceLimit || json.Unmarshal(data, &entries) != nil {
		return nil, nil
	}
	table := make(priceTable, len(entries))
	for model, entry := range entries {
		for _, v := range []*float64{entry.Input, entry.Output, entry.Read, entry.Write} {
			if v != nil && (math.Signbit(*v) || *v > math.MaxFloat64/1e6) {
				return nil, nil
			}
		}
		if model == "" || (entry.Input == nil && entry.Output == nil) {
			continue
		}
		var zero float64
		in := cmp.Or(entry.Input, &zero)
		table[model] = price{*in * 1e6, *cmp.Or(entry.Output, &zero) * 1e6, *cmp.Or(entry.Read, in) * 1e6, *cmp.Or(entry.Write, in) * 1e6}
	}
	if len(table) < 100 {
		return nil, nil
	}
	for _, model := range []string{"gpt-4o", "claude-sonnet-4-6", "claude-opus-4-8"} {
		if _, ok := table[model]; !ok {
			return nil, nil
		}
	}
	for model, entry := range entries {
		if model == "" || (entry.Input == nil && entry.Output == nil) {
			continue
		}
		for _, alias := range entry.Aliases {
			alias = strings.TrimSpace(alias)
			if alias == "" {
				continue
			}
			if other, ok := table[alias]; ok && other != table[model] {
				return nil, nil
			}
			table[alias] = table[model]
		}
	}
	return data, table
}
