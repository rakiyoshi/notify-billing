package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type slackMessage struct {
	Attachments []slackAttachment `json:"attachments"`
}

type slackAttachment struct {
	Color   string `json:"color"`
	Pretext string `json:"pretext"`
	Text    string `json:"text"`
}

func buildMessage(start, end time.Time, total float64, services []serviceCost) slackMessage {
	var lines []string
	for _, s := range services {
		amount := formatAmount(s.amount)
		if amount == "0.0" || amount == "-0.0" {
			continue
		}
		lines = append(lines, fmt.Sprintf("- %s: %s USD", s.name, amount))
	}
	return slackMessage{Attachments: []slackAttachment{{
		Color: "good",
		Pretext: fmt.Sprintf("%s～%sの請求額は、%s USDです。",
			start.Format("01/02"), end.AddDate(0, 0, -1).Format("01/02"), formatAmount(total)),
		Text: strings.Join(lines, "\n"),
	}}}
}

// formatAmount rounds to two decimals and drops a trailing zero, but always
// keeps one decimal: 12.34, 12.3, 12.0.
func formatAmount(amount float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(amount, 'f', 2, 64), "0")
}

func (n *notifier) postSlack(ctx context.Context, webhookURL string, message slackMessage) error {
	body, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("encode Slack message: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create Slack request: %w", withoutURL(err))
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := n.http.Do(req)
	if err != nil {
		return fmt.Errorf("post to Slack: %w", withoutURL(err))
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read Slack response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("post to Slack: %s: %s", resp.Status, respBody)
	}
	log.Printf("Slack response: %s", respBody)
	return nil
}

// withoutURL unwraps url.Error, whose message contains the URL. The webhook URL
// is a secret and must not reach the logs.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}
