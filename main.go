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
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

const costMetric = "AmortizedCost"

type costExplorerAPI interface {
	GetCostAndUsage(context.Context, *costexplorer.GetCostAndUsageInput, ...func(*costexplorer.Options)) (*costexplorer.GetCostAndUsageOutput, error)
}

type ssmAPI interface {
	GetParameter(context.Context, *ssm.GetParameterInput, ...func(*ssm.Options)) (*ssm.GetParameterOutput, error)
}

type notifier struct {
	ce               costExplorerAPI
	ssm              ssmAPI
	http             *http.Client
	webhookParamName string
	now              func() time.Time
}

type serviceCost struct {
	name   string
	amount float64
}

type slackMessage struct {
	Attachments []slackAttachment `json:"attachments"`
}

type slackAttachment struct {
	Color   string `json:"color"`
	Pretext string `json:"pretext"`
	Text    string `json:"text"`
}

func main() {
	cfg, err := config.LoadDefaultConfig(context.Background())
	if err != nil {
		log.Fatalf("load AWS config: %v", err)
	}
	n := &notifier{
		ce:               costexplorer.NewFromConfig(cfg),
		ssm:              ssm.NewFromConfig(cfg),
		http:             http.DefaultClient,
		webhookParamName: os.Getenv("WEBHOOKURL_PARAM_NAME"),
		now:              time.Now,
	}
	lambda.Start(n.run)
}

func (n *notifier) run(ctx context.Context) error {
	start, end := billingPeriod(n.now().UTC())

	total, err := n.totalCost(ctx, start, end)
	if err != nil {
		return err
	}
	services, err := n.serviceCosts(ctx, start, end)
	if err != nil {
		return err
	}
	webhookURL, err := n.webhookURL(ctx)
	if err != nil {
		return err
	}
	return n.postSlack(ctx, webhookURL, buildMessage(start, end, total, services))
}

// billingPeriod returns the month to date as [start, end). On the first of the
// month that range is empty, so it returns the whole previous month instead.
func billingPeriod(now time.Time) (start, end time.Time) {
	end = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	start = end.AddDate(0, 0, 1-end.Day())
	if start.Equal(end) {
		start = start.AddDate(0, -1, 0)
	}
	return start, end
}

func (n *notifier) totalCost(ctx context.Context, start, end time.Time) (float64, error) {
	result, err := n.monthlyCost(ctx, start, end, nil)
	if err != nil {
		return 0, fmt.Errorf("get total cost: %w", err)
	}
	amount, err := parseAmount(result.Total)
	if err != nil {
		return 0, fmt.Errorf("get total cost: %w", err)
	}
	return amount, nil
}

func (n *notifier) serviceCosts(ctx context.Context, start, end time.Time) ([]serviceCost, error) {
	result, err := n.monthlyCost(ctx, start, end, []types.GroupDefinition{
		{Type: types.GroupDefinitionTypeDimension, Key: aws.String("SERVICE")},
	})
	if err != nil {
		return nil, fmt.Errorf("get cost by service: %w", err)
	}
	costs := make([]serviceCost, 0, len(result.Groups))
	for _, group := range result.Groups {
		name := strings.Join(group.Keys, ", ")
		amount, err := parseAmount(group.Metrics)
		if err != nil {
			return nil, fmt.Errorf("get cost of %q: %w", name, err)
		}
		costs = append(costs, serviceCost{name: name, amount: amount})
	}
	return costs, nil
}

func (n *notifier) monthlyCost(ctx context.Context, start, end time.Time, groupBy []types.GroupDefinition) (types.ResultByTime, error) {
	out, err := n.ce.GetCostAndUsage(ctx, &costexplorer.GetCostAndUsageInput{
		TimePeriod: &types.DateInterval{
			Start: aws.String(start.Format(time.DateOnly)),
			End:   aws.String(end.Format(time.DateOnly)),
		},
		Granularity: types.GranularityMonthly,
		Metrics:     []string{costMetric},
		GroupBy:     groupBy,
	})
	if err != nil {
		return types.ResultByTime{}, err
	}
	if len(out.ResultsByTime) == 0 {
		return types.ResultByTime{}, errors.New("Cost Explorer returned no results")
	}
	return out.ResultsByTime[0], nil
}

func parseAmount(metrics map[string]types.MetricValue) (float64, error) {
	metric, ok := metrics[costMetric]
	if !ok {
		return 0, fmt.Errorf("metric %s is missing", costMetric)
	}
	return strconv.ParseFloat(aws.ToString(metric.Amount), 64)
}

func (n *notifier) webhookURL(ctx context.Context) (string, error) {
	out, err := n.ssm.GetParameter(ctx, &ssm.GetParameterInput{
		Name:           aws.String(n.webhookParamName),
		WithDecryption: aws.Bool(true),
	})
	if err != nil {
		return "", fmt.Errorf("get webhook URL from SSM: %w", err)
	}
	return aws.ToString(out.Parameter.Value), nil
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
