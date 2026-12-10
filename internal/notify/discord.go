package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	ColorGreen = 0x2ECC71
	ColorAmber = 0xF39C12
	ColorRed   = 0xE74C3C
)

// EmbedField is a single key/value field inside a Discord embed.
type EmbedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

// Discord sends event alerts to a Discord channel webhook.
type Discord struct {
	WebhookURL string
	HTTPClient *http.Client
}

// NewDiscord constructs a Discord webhook notifier.
func NewDiscord(webhookURL string) *Discord {
	return &Discord{
		WebhookURL: webhookURL,
		HTTPClient: &http.Client{Timeout: 8 * time.Second},
	}
}

type discordPayload struct {
	Username string         `json:"username,omitempty"`
	Embeds   []discordEmbed `json:"embeds"`
}

type discordEmbed struct {
	Title       string       `json:"title"`
	Description string       `json:"description,omitempty"`
	Color       int          `json:"color"`
	Fields      []EmbedField `json:"fields,omitempty"`
	Timestamp   string       `json:"timestamp,omitempty"`
}

// Send posts a color-coded embed to Discord. If WebhookURL is empty, it is a no-op.
func (d *Discord) Send(ctx context.Context, title, description string, color int, fields []EmbedField) error {
	if d == nil || d.WebhookURL == "" {
		return nil
	}

	payload := discordPayload{
		Username: "HE Witness Watchdog",
		Embeds: []discordEmbed{
			{
				Title:       title,
				Description: description,
				Color:       color,
				Fields:      fields,
				Timestamp:   time.Now().UTC().Format(time.RFC3339),
			},
		},
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal discord payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.WebhookURL, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("build discord request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := d.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("post discord webhook: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("discord webhook HTTP %d: %s", resp.StatusCode, string(body))
	}
	return nil
}
