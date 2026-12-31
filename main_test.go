package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
)

func TestBillingPeriod(t *testing.T) {
	tests := []struct{ name, now, start, end string }{
		{"mid month", "2024-05-20", "2024-05-01", "2024-05-20"},
		{"second of month", "2024-05-02", "2024-05-01", "2024-05-02"},
		{"first of month", "2024-07-01", "2024-06-01", "2024-07-01"},
		{"first of March in a leap year", "2024-03-01", "2024-02-01", "2024-03-01"},
		{"first of January", "2024-01-01", "2023-12-01", "2024-01-01"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now, err := time.Parse(time.DateOnly, tt.now)
			if err != nil {
				t.Fatal(err)
			}
			start, end := billingPeriod(now.Add(9 * time.Hour))
			if got := start.Format(time.DateOnly); got != tt.start {
				t.Errorf("start = %s, want %s", got, tt.start)
			}
			if got := end.Format(time.DateOnly); got != tt.end {
				t.Errorf("end = %s, want %s", got, tt.end)
			}
		})
	}
}

func TestFormatAmount(t *testing.T) {
	for amount, want := range map[float64]string{
		0: "0.0", 12: "12.0", 100: "100.0", 12.3: "12.3", 12.345678: "12.35", 0.004: "0.0", -1.5: "-1.5", 2.675: "2.67",
	} {
		if got := formatAmount(amount); got != want {
			t.Errorf("formatAmount(%v) = %s, want %s", amount, got, want)
		}
	}
}

type fakeCostExplorer struct{ t *testing.T }

func (f fakeCostExplorer) GetCostAndUsage(_ context.Context, in *costexplorer.GetCostAndUsageInput, _ ...func(*costexplorer.Options)) (*costexplorer.GetCostAndUsageOutput, error) {
	if start, end := aws.ToString(in.TimePeriod.Start), aws.ToString(in.TimePeriod.End); start != "2024-05-01" || end != "2024-05-20" {
		f.t.Errorf("period = %s to %s", start, end)
	}
	cost := func(amount string) map[string]types.MetricValue {
		return map[string]types.MetricValue{"AmortizedCost": {Amount: aws.String(amount)}}
	}
	result := types.ResultByTime{Total: cost("15.8049")}
	if len(in.GroupBy) > 0 {
		result = types.ResultByTime{Groups: []types.Group{
			{Keys: []string{"AWS Lambda"}, Metrics: cost("0.0000012")},
			{Keys: []string{"Amazon S3"}, Metrics: cost("3.5")},
			{Keys: []string{"Tax"}, Metrics: cost("12.3049")},
			{Keys: []string{"Refund"}, Metrics: cost("-0.0001")},
		}}
	}
	return &costexplorer.GetCostAndUsageOutput{ResultsByTime: []types.ResultByTime{result}}, nil
}

type fakeSSM struct {
	t   *testing.T
	url string
}

func (f fakeSSM) GetParameter(_ context.Context, in *ssm.GetParameterInput, _ ...func(*ssm.Options)) (*ssm.GetParameterOutput, error) {
	if aws.ToString(in.Name) != "/Slack/test/Billing/WebhookUrl" || !aws.ToBool(in.WithDecryption) {
		f.t.Errorf("unexpected GetParameter input: %+v", in)
	}
	return &ssm.GetParameterOutput{Parameter: &ssmtypes.Parameter{Value: aws.String(f.url)}}, nil
}

func newTestNotifier(t *testing.T, url string) *notifier {
	return &notifier{
		ce:               fakeCostExplorer{t},
		ssm:              fakeSSM{t, url},
		http:             http.DefaultClient,
		webhookParamName: "/Slack/test/Billing/WebhookUrl",
		now:              func() time.Time { return time.Date(2024, 5, 20, 0, 0, 0, 0, time.UTC) },
	}
}

func TestRunPostsToSlack(t *testing.T) {
	var got slackMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		io.WriteString(w, "ok")
	}))
	defer server.Close()

	if err := newTestNotifier(t, server.URL).run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(got.Attachments) != 1 {
		t.Fatalf("attachments = %+v", got.Attachments)
	}
	want := slackAttachment{
		Color:   "good",
		Pretext: "05/01～05/19の請求額は、15.8 USDです。",
		Text:    "- Amazon S3: 3.5 USD\n- Tax: 12.3 USD",
	}
	if got.Attachments[0] != want {
		t.Errorf("attachment = %+v, want %+v", got.Attachments[0], want)
	}
}

func TestRunFailsOnSlackError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no_service", http.StatusNotFound)
	}))
	defer server.Close()

	err := newTestNotifier(t, server.URL).run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "no_service") {
		t.Errorf("err = %v, want it to contain the Slack response", err)
	}
}

func TestRunDoesNotLeakWebhookURL(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close() // refuse connections

	for _, url := range []string{server.URL + "/secret", "http://bad host/secret"} {
		err := newTestNotifier(t, url).run(context.Background())
		if err == nil {
			t.Errorf("%s: want an error", url)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("error leaks the webhook URL: %v", err)
		}
	}
}
