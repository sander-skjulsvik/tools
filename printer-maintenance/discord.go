package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// discordClient posts to the webhook; tests replace it.
var discordClient = &http.Client{Timeout: 30 * time.Second}

// Embed colours by severity.
var discordColors = map[string]int{"ok": 0x2ECC71, "warning": 0xF1C40F, "error": 0xE74C3C}

type discordEmbed struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Color       int    `json:"color"`
	Timestamp   string `json:"timestamp"`
}

type discordMessage struct {
	Username        string         `json:"username"`
	Embeds          []discordEmbed `json:"embeds"`
	AllowedMentions struct {
		Parse []string `json:"parse"`
	} `json:"allowed_mentions"`
}

// discordPayload puts the report in one embed: the subject as title, the
// fixed-width table in a code block, coloured by severity. Mentions are
// disabled, so text from the printer can never ping anyone.
func discordPayload(rep *Report) ([]byte, error) {
	const maxTitle, maxDescription = 256, 4096
	title := rep.Subject()
	if r := []rune(title); len(r) > maxTitle {
		title = string(r[:maxTitle-1]) + "…"
	}
	text := rep.Text()
	if r := []rune(text); len(r) > maxDescription-8 {
		text = string(r[:maxDescription-9]) + "…"
	}
	msg := discordMessage{
		Username: "Printer maintenance",
		Embeds: []discordEmbed{{
			Title:       title,
			Description: "```\n" + text + "```",
			Color:       discordColors[rep.Severity()],
			Timestamp:   rep.Time.UTC().Format(time.RFC3339),
		}},
	}
	msg.AllowedMentions.Parse = []string{}
	return json.Marshal(msg)
}

// sendDiscord posts the report to a webhook. The webhook URL is a secret (its
// path holds the token), so it is kept out of every error this returns.
func sendDiscord(ctx context.Context, client *http.Client, webhookURL string, rep *Report) error {
	body, err := discordPayload(rep)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid Discord webhook URL")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // drop the URL
		}
		return fmt.Errorf("posting to Discord: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("Discord answered %s: %s", resp.Status, bytes.TrimSpace(detail))
	}
	return nil
}
